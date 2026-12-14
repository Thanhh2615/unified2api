package engine

import (
	"crypto/rand"
	"crypto/sha3"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/net/html"
)

// ScriptSrcParser extracts ChatGPT web build identifiers and script sources from HTML.
type ScriptSrcParser struct {
	ScriptSources []string
	DataBuild     string
	BuildNumber   string
}

// POW solves OpenAI Sentinel proof-of-work challenges.
type POW struct{}

var processStarted = time.Now()

var navigatorKeys = []string{
	"registerProtocolHandler\u2212function registerProtocolHandler() { [native code] }",
	"storage\u2212[object StorageManager]",
	"locks\u2212[object LockManager]",
	"appCodeName\u2212Mozilla",
	"permissions\u2212[object Permissions]",
	"share\u2212function share() { [native code] }",
	"webdriver\u2212false",
	"managed\u2212[object NavigatorManagedData]",
	"canShare\u2212function canShare() { [native code] }",
	"vendor\u2212Google Inc.",
	"mediaDevices\u2212[object MediaDevices]",
	"vibrate\u2212function vibrate() { [native code] }",
	"storageBuckets\u2212[object StorageBucketManager]",
	"mediaCapabilities\u2212[object MediaCapabilities]",
	"cookieEnabled\u2212true",
	"virtualKeyboard\u2212[object VirtualKeyboard]",
	"product\u2212Gecko",
	"presentation\u2212[object Presentation]",
	"onLine\u2212true",
	"mimeTypes\u2212[object MimeTypeArray]",
	"credentials\u2212[object CredentialsContainer]",
	"serviceWorker\u2212[object ServiceWorkerContainer]",
	"keyboard\u2212[object Keyboard]",
	"gpu\u2212[object GPU]",
	"doNotTrack",
	"serial\u2212[object Serial]",
	"pdfViewerEnabled\u2212true",
	"language\u2212en-US",
	"geolocation\u2212[object Geolocation]",
	"userAgentData\u2212[object NavigatorUAData]",
	"getUserMedia\u2212function getUserMedia() { [native code] }",
	"sendBeacon\u2212function sendBeacon() { [native code] }",
	"hardwareConcurrency\u221232",
	"windowControlsOverlay\u2212[object WindowControlsOverlay]",
}

var windowKeys = []string{
	"0", "window", "self", "document", "name", "location", "customElements", "history", "navigation",
	"innerWidth", "innerHeight", "scrollX", "scrollY", "visualViewport", "screenX", "screenY",
	"outerWidth", "outerHeight", "devicePixelRatio", "screen", "chrome", "navigator", "onresize",
	"performance", "crypto", "indexedDB", "sessionStorage", "localStorage", "scheduler", "alert",
	"atob", "btoa", "fetch", "matchMedia", "postMessage", "queueMicrotask", "requestAnimationFrame",
	"setInterval", "setTimeout", "caches", "__NEXT_DATA__", "__BUILD_MANIFEST", "__NEXT_PRELOADREADY",
}

func (p POW) BuildPToken(userAgent string, scriptSources []string, dataBuild string) string {
	cfg := p.BuildConfig(userAgent, scriptSources, dataBuild)
	data, _ := json.Marshal(cfg)
	return "gAAAAAC" + base64.StdEncoding.EncodeToString(data)
}

func (p POW) BuildProofToken(seed, difficulty, userAgent string, scriptSources []string, dataBuild string) (string, error) {
	diff := strings.ToLower(strings.TrimSpace(difficulty))
	if diff == "" {
		return "", errors.New("sentinel difficulty is empty")
	}
	if _, err := hex.DecodeString(diff + strings.Repeat("0", len(diff)%2)); err != nil {
		return "", err
	}
	cfg := p.BuildConfig(userAgent, scriptSources, dataBuild)
	seedBytes := []byte(seed)
	prefixBytes := (len(diff) + 1) / 2
	if prefixBytes > 64 {
		prefixBytes = 64
	}
	for nonce := range 500000 {
		cfg[3], cfg[9] = nonce, nonce>>1
		data, _ := json.Marshal(cfg)
		encoded := base64.StdEncoding.EncodeToString(data)
		h := sha3.New512()
		_, _ = h.Write(seedBytes)
		_, _ = h.Write([]byte(encoded))
		var sum [64]byte
		h.Sum(sum[:0])
		if hex.EncodeToString(sum[:prefixBytes])[:len(diff)] <= diff {
			return "gAAAAAB" + encoded, nil
		}
	}
	return "", errors.New("failed to solve sentinel proof-of-work challenge")
}

func (POW) BuildConfig(userAgent string, scriptSources []string, dataBuild string) []any {
	cores := []int{8, 16, 24, 32}
	screens := []int{3000, 2340, 4000, 6000}
	docKeys := []string{"__reactContainer$fzelfjyxej8", "_reactListening5dehydibo78", "location"}
	scriptSource := "https://chatgpt.com/backend-api/sentinel/sdk.js"
	if len(scriptSources) > 0 {
		scriptSource = scriptSources[randomIndex(len(scriptSources))]
	}
	elapsed := float64(time.Since(processStarted).Nanoseconds()) / 1e6
	return []any{
		screens[randomIndex(len(screens))],
		time.Now().In(time.FixedZone("EST", -5*3600)).Format("Mon Jan 02 2006 15:04:05") + " GMT-0500 (Eastern Standard Time)",
		4294705152,
		1,
		userAgent,
		scriptSource,
		dataBuild,
		"en-US",
		"en-US,es-US,en,es",
		randomFloat(),
		navigatorKeys[randomIndex(len(navigatorKeys))],
		docKeys[randomIndex(len(docKeys))],
		windowKeys[randomIndex(len(windowKeys))],
		elapsed,
		uuid.NewString(),
		"",
		cores[randomIndex(len(cores))],
		float64(time.Now().UnixMilli()) - elapsed,
		0, 0, 0, 0, 0, 0, 0,
	}
}

var buildSrcPattern = regexp.MustCompile(`c/[^/]*/_`)

func (p *ScriptSrcParser) Parse(reader io.Reader) error {
	tokenizer := html.NewTokenizer(reader)
	for {
		switch tokenizer.Next() {
		case html.ErrorToken:
			if err := tokenizer.Err(); err != io.EOF {
				return err
			}
			return nil
		case html.StartTagToken, html.SelfClosingTagToken:
			token := tokenizer.Token()
			attrs := map[string]string{}
			for _, attr := range token.Attr {
				attrs[attr.Key] = attr.Val
			}
			if token.Data == "html" {
				p.DataBuild, p.BuildNumber = attrs["data-build"], attrs["data-seq"]
				if p.DataBuild == "" {
					p.DataBuild = attrs["data-client-build-revision"]
				}
			}
			if token.Data == "script" && attrs["src"] != "" {
				p.ScriptSources = append(p.ScriptSources, attrs["src"])
				if p.DataBuild == "" {
					p.DataBuild = buildSrcPattern.FindString(attrs["src"])
				}
			}
		}
	}
}

func randomIndex(limit int) int {
	if limit <= 1 {
		return 0
	}
	value, _ := rand.Int(rand.Reader, big.NewInt(int64(limit)))
	return int(value.Int64())
}

func randomFloat() float64 {
	value, _ := rand.Int(rand.Reader, big.NewInt(1<<53))
	return float64(value.Int64()) / float64(1<<53)
}
