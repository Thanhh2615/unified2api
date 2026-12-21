package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

type fallbackCall struct {
	prompt, latest string
	mc             ModelConfig
	streaming      bool
	images         int
}

func stubImageFallback(t *testing.T, models string, paid bool,
	gen func(mc ModelConfig, onDelta func(string)) (*StreamResult, error)) *[]fallbackCall {
	t.Helper()
	oldRT, oldGen, oldPaid := rtCfg(), generateWithFiles, imageFallbackPaid
	t.Cleanup(func() {
		rtMu.Lock()
		rtVal = oldRT
		rtMu.Unlock()
		generateWithFiles, imageFallbackPaid = oldGen, oldPaid
	})
	rtMu.Lock()
	rtVal.ImageFallbackModels = models
	rtMu.Unlock()
	imageFallbackPaid = func(int64, int64) bool { return paid }
	calls := &[]fallbackCall{}
	generateWithFiles = func(ctx context.Context, prompt, latest string, mc ModelConfig, pending []pendingUpload,
		onDelta, onReasoning func(string)) (*StreamResult, error) {
		*calls = append(*calls, fallbackCall{prompt, latest, mc, onDelta != nil || onReasoning != nil, len(pending)})
		return gen(mc, onDelta)
	}
	return calls
}

func failedImage() (*StreamResult, error) {
	return &StreamResult{AccountID: 7, ProxyID: 3}, fmt.Errorf("read body: %w", errUpstreamFailureReply)
}

func TestImageFallbackAfterFailureReply(t *testing.T) {
	png := []byte("PNGDATA")
	calls := stubImageFallback(t, "gemini-4-carbon, gemini-4-neon", true,
		func(mc ModelConfig, _ func(string)) (*StreamResult, error) {
			switch mc.HexID {
			case Models["gemini-image"].HexID:
				return failedImage()
			case hexArgon4:
				return &StreamResult{UpstreamModel: "4 Carbon"}, nil
			default:
				return &StreamResult{UpstreamModel: "Nano Banana 2.1",
					Artifacts: []MediaArtifact{{Mime: "image/png", Data: png}}}, nil
			}
		})
	text, tcs, res, err := callGemini(context.Background(), "a cat", "a cat", Models["gemini-image"], nil,
		[]pendingUpload{{Data: []byte("x"), Kind: 1}}, func(string) {}, func(string) {})
	if err != nil {
		t.Fatalf("fallback should succeed: %v", err)
	}
	if want := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png); !strings.Contains(text, want) {
		t.Fatalf("image not in reply: %q", text)
	}
	if tcs != nil || res.UpstreamModel != "Nano Banana 2.1" {
		t.Fatalf("result should come from the fallback request: %+v", res)
	}
	if len(*calls) != 3 {
		t.Fatalf("want gemini-image + carbon + neon, got %d calls", len(*calls))
	}
	if !(*calls)[0].streaming {
		t.Fatal("the original request must keep the client's callbacks")
	}
	for i, want := range []string{hexArgon4, hexNeon4} {
		c := (*calls)[i+1]
		if c.mc.HexID != want || c.mc.Tool != 0 {
			t.Errorf("call %d: model %+v, want text model %s", i+1, c.mc, want)
		}
		if c.mc.PinAccountID != 7 {
			t.Errorf("call %d: must stay on the account that failed, got %d", i+1, c.mc.PinAccountID)
		}
		if c.mc.Upstream != "" {
			t.Errorf("call %d: strict_model would flag Nano Banana as a downgrade", i+1)
		}
		if c.prompt != "Generate an image: a cat" || c.latest != "Generate an image: a cat" {
			t.Errorf("call %d: prompt %q / %q", i+1, c.prompt, c.latest)
		}
		if c.streaming {
			t.Errorf("call %d: nothing may reach the client before an image is in hand", i+1)
		}
		if c.images != 1 {
			t.Errorf("call %d: input images dropped", i+1)
		}
	}
}

func TestImageFallbackNotTriggered(t *testing.T) {
	failure := func(mc ModelConfig, _ func(string)) (*StreamResult, error) { return failedImage() }
	for _, tc := range []struct {
		name   string
		models string
		paid   bool
		model  string
		gen    func(ModelConfig, func(string)) (*StreamResult, error)
	}{
		{"off", "", true, "gemini-image", failure},
		{"free account", "gemini-4-carbon", false, "gemini-image", failure},
		{"gif", "gemini-4-carbon", true, "gemini-gif", failure},
		{"not a failure reply", "gemini-4-carbon", true, "gemini-image",
			func(ModelConfig, func(string)) (*StreamResult, error) {
				return &StreamResult{AccountID: 7}, errors.New("upstream returned no content frame (raw 288 bytes)")
			}},
		{"anonymous", "gemini-4-carbon", true, "gemini-image",
			func(ModelConfig, func(string)) (*StreamResult, error) {
				return &StreamResult{}, errUpstreamFailureReply
			}},
		{"already streamed", "gemini-4-carbon", true, "gemini-image",
			func(mc ModelConfig, onDelta func(string)) (*StreamResult, error) {
				if onDelta != nil {
					onDelta("partial")
				}
				return failedImage()
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := stubImageFallback(t, tc.models, tc.paid, tc.gen)
			_, _, _, err := callGemini(context.Background(), "a cat", "a cat", Models[tc.model], nil, nil, func(string) {}, nil)
			if err == nil {
				t.Fatal("want the original error")
			}
			if len(*calls) != 1 {
				t.Fatalf("no fallback expected, got %d calls", len(*calls))
			}
			if strings.Contains(err.Error(), "image fallback") {
				t.Fatalf("want the original error untouched: %v", err)
			}
		})
	}
}

func TestImageFallbackAllFail(t *testing.T) {
	calls := stubImageFallback(t, "gemini-4-carbon,gemini-4-neon", true,
		func(mc ModelConfig, _ func(string)) (*StreamResult, error) {
			switch mc.HexID {
			case Models["gemini-image"].HexID:
				return failedImage()
			case hexArgon4:
				return &StreamResult{}, errUpstreamFailureReply
			default:
				return &StreamResult{UpstreamModel: "Lyria 3",
					Artifacts: []MediaArtifact{{Mime: "audio/mpeg", Data: []byte("x")}}}, nil
			}
		})
	text, _, res, err := callGemini(context.Background(), "a cat", "a cat", Models["gemini-image"], nil, nil, nil, nil)
	if err == nil || text != "" {
		t.Fatalf("want an error when no fallback produced an image, got %q", text)
	}
	if !errors.Is(err, errUpstreamFailureReply) {
		t.Fatalf("the original cause must stay matchable: %v", err)
	}
	for _, want := range []string{"gemini-4-carbon", "gemini-4-neon", "Lyria 3"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error should mention %q: %v", want, err)
		}
	}
	if res == nil || res.AccountID != 7 {
		t.Fatalf("failure should keep the original attribution: %+v", res)
	}
	if (*calls)[0].streaming {
		t.Fatal("a non-streaming request must stay non-streaming")
	}
}

func TestImageFallbackModelsConfig(t *testing.T) {
	for _, tc := range []struct {
		v  string
		ok bool
	}{
		{"", true},
		{"gemini-4-carbon, gemini-4-neon", true},
		{"gemini-image", false},
		{"gemini-4-carbon,nope", false},
	} {
		if err := validateImageFallbackModels(tc.v); (err == nil) != tc.ok {
			t.Errorf("%q: err=%v, want ok=%v", tc.v, err, tc.ok)
		}
	}

	saved := cfg
	t.Cleanup(func() { cfg = saved; initRuntimeConfig() })
	cfg = defaultConfig()
	cfg.DBPath = saved.DBPath
	initRuntimeConfig()
	c := rtCfg()
	c.ImageFallbackModels = "gemini-music"
	if err := validateRuntimeConfig(c); err == nil {
		t.Error("panel save must reject a media model")
	}
}

func TestImageFallbackModelsPrunedOnLoad(t *testing.T) {
	Models["tmp-retired"] = ModelConfig{HexID: hexFlash36, Mode: 1, Retired: "gone"}
	saved, oldKV := cfg, kvGet(runtimeConfigKey)
	t.Cleanup(func() {
		delete(Models, "tmp-retired")
		_ = kvSet(runtimeConfigKey, oldKV)
		cfg = saved
		initRuntimeConfig()
	})
	cfg = defaultConfig()
	cfg.DBPath = saved.DBPath
	cfg.ImageFallbackModels = "tmp-retired,gemini-4-carbon"
	if err := kvSet(runtimeConfigKey, ""); err != nil {
		t.Fatal(err)
	}
	initRuntimeConfig()
	if got := rtCfg().ImageFallbackModels; got != "gemini-4-carbon" {
		t.Fatalf("config.json value not pruned: %q", got)
	}

	cfg.ImageFallbackModels = ""
	initRuntimeConfig()
	c := rtCfg()
	c.RetryAttempts = 7
	c.ImageFallbackModels = "gemini-4-carbon,tmp-retired, gemini-4-neon"
	b, _ := json.Marshal(c)
	if err := kvSet(runtimeConfigKey, string(b)); err != nil {
		t.Fatal(err)
	}
	initRuntimeConfig()
	got := rtCfg()
	if got.RetryAttempts != 7 {
		t.Fatal("saved panel config was dropped")
	}
	if got.ImageFallbackModels != "gemini-4-carbon,gemini-4-neon" {
		t.Fatalf("retired name not pruned: %q", got.ImageFallbackModels)
	}
}

func TestImageFallbackWaitsForAccountPacing(t *testing.T) {
	png := []byte("PNG-AFTER-PACING")
	var slept time.Duration
	oldSleep := accountPacingSleepFn
	t.Cleanup(func() { accountPacingSleepFn = oldSleep })
	accountPacingSleepFn = func(d time.Duration) { slept += d }

	carbonAttempts := 0
	calls := stubImageFallback(t, "gemini-4-carbon", true,
		func(mc ModelConfig, _ func(string)) (*StreamResult, error) {
			if mc.HexID == Models["gemini-image"].HexID {
				return failedImage()
			}
			carbonAttempts++
			if carbonAttempts == 1 {
				return &StreamResult{AccountID: 7}, &RateLimitError{Reason: "account_pacing", ProxyID: -1, RetryAfter: 2 * time.Second}
			}
			return &StreamResult{
				UpstreamModel: "Nano Banana 2.1",
				Artifacts:     []MediaArtifact{{Mime: "image/png", Data: png}},
			}, nil
		})

	text, _, res, err := callGemini(context.Background(), "a cat", "a cat", Models["gemini-image"], nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("fallback after pacing sleep should succeed: %v", err)
	}
	if slept != 2*time.Second {
		t.Fatalf("slept = %v, want 2s", slept)
	}
	if len(*calls) != 3 || carbonAttempts != 2 {
		t.Fatalf("calls=%d carbonAttempts=%d, want 3 and 2", len(*calls), carbonAttempts)
	}
	if want := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png); !strings.Contains(text, want) || res.UpstreamModel != "Nano Banana 2.1" {
		t.Fatalf("unexpected reply: text=%q res=%+v", text, res)
	}
}

func TestAccountIsPaidFailClosedWhenProxyUnusableAndDirectDisabled(t *testing.T) {
	withPoolCookie(t)
	accts := accountList()
	if len(accts) == 0 {
		t.Fatal("expected seeded cookie account")
	}
	acct := accts[0]
	key := xsrfKey(acct.Cookie, acct.AuthUser)

	oldRT := rtCfg()
	proxyMu.Lock()
	oldProxies := append([]Proxy(nil), proxyCache...)
	proxyCache = []Proxy{
		{ID: 101, Name: "cooling", URL: "http://127.0.0.1:18081", Enabled: true, FailCount: proxyFailThreshold, LastUsed: time.Now().Unix()},
		{ID: 102, Name: "usable", URL: "http://127.0.0.1:18082", Enabled: true, FailCount: 0},
	}
	proxyMu.Unlock()

	xsrfMu.Lock()
	oldXSRF, hadXSRF := xsrfCache[key]
	xsrfCache[key] = xsrfEntry{token: "cached-xsrf", fetched: time.Now()}
	xsrfMu.Unlock()

	tierMu.Lock()
	oldTier, hadTier := tierCache[key]
	tierCache[key] = tierEntry{tier: 6, fetched: time.Now(), ttl: tierTTL}
	tierMu.Unlock()

	t.Cleanup(func() {
		rtMu.Lock()
		rtVal = oldRT
		rtMu.Unlock()
		proxyMu.Lock()
		proxyCache = oldProxies
		proxyMu.Unlock()
		xsrfMu.Lock()
		if hadXSRF {
			xsrfCache[key] = oldXSRF
		} else {
			delete(xsrfCache, key)
		}
		xsrfMu.Unlock()
		tierMu.Lock()
		if hadTier {
			tierCache[key] = oldTier
		} else {
			delete(tierCache, key)
		}
		tierMu.Unlock()
	})

	rtMu.Lock()
	rtVal.FallbackDirect = false
	rtVal.ProxyCooldownMin = 15
	rtMu.Unlock()

	if accountIsPaid(acct.ID, 0) {
		t.Fatal("accountIsPaid with proxyID=0 must fail closed when proxies exist and FallbackDirect=false")
	}
	if accountIsPaid(acct.ID, 101) {
		t.Fatal("accountIsPaid with cooling proxy must fail closed when FallbackDirect=false")
	}
	if !accountIsPaid(acct.ID, 102) {
		t.Fatal("accountIsPaid with usable proxy should resolve cached paid tier")
	}

	// Even when all configured non-trashed proxies are disabled, FallbackDirect=false must still fail closed.
	proxyMu.Lock()
	proxyCache = []Proxy{
		{ID: 103, Name: "disabled", URL: "http://127.0.0.1:18083", Enabled: false, FailCount: 0},
	}
	proxyMu.Unlock()
	if accountIsPaid(acct.ID, 0) || accountIsPaid(acct.ID, 103) {
		t.Fatal("accountIsPaid must fail closed when all configured proxies are disabled and FallbackDirect=false")
	}

	// When FallbackDirect=true and bound proxy is cooling, prefer another usable proxy over direct egress.
	proxyMu.Lock()
	proxyCache = []Proxy{
		{ID: 101, Name: "cooling", URL: "http://127.0.0.1:18081", Enabled: true, FailCount: proxyFailThreshold, LastUsed: time.Now().Unix()},
		{ID: 102, Name: "usable", URL: "http://127.0.0.1:18082", Enabled: true, FailCount: 0},
	}
	proxyMu.Unlock()
	rtMu.Lock()
	rtVal.FallbackDirect = true
	rtMu.Unlock()
	if gotURL, ok := resolveTierProxyURL(101); !ok || gotURL != "http://127.0.0.1:18082" {
		t.Fatalf("resolveTierProxyURL(101) with FallbackDirect=true = (%q, %v), want usable proxy", gotURL, ok)
	}
}
