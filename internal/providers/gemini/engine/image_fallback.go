package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
)

// Image fallback (#134): when gemini-image returns errUpstreamFailureReply after retries,
// retry sequentially with configured text models on the same paid account so upstream routes
// into Nano Banana automatically.

var imageFallbackPaid = accountIsPaid

func parseImageFallbackModels(s string) []string {
	var names []string
	for _, n := range strings.Split(s, ",") {
		if n = strings.TrimSpace(n); n != "" {
			names = append(names, n)
		}
	}
	return names
}

func imageFallbackModel(name string) (ModelConfig, error) {
	mc, ok := Models[name]
	switch {
	case !ok:
		return ModelConfig{}, fmt.Errorf("unknown model %s", name)
	case mc.Retired != "":
		return ModelConfig{}, fmt.Errorf("%s is retired", name)
	case mc.Tool != 0:
		return ModelConfig{}, fmt.Errorf("%s is not a text model", name)
	}
	return mc, nil
}

func pruneImageFallbackModels(c *RuntimeConfig) {
	var keep []string
	for _, name := range parseImageFallbackModels(c.ImageFallbackModels) {
		if _, err := imageFallbackModel(name); err != nil {
			fmt.Fprintf(os.Stderr, "[config] image_fallback_models pruned %s: %v\n", name, err)
			continue
		}
		keep = append(keep, name)
	}
	c.ImageFallbackModels = strings.Join(keep, ",")
}

func validateImageFallbackModels(s string) error {
	for _, name := range parseImageFallbackModels(s) {
		if _, err := imageFallbackModel(name); err != nil {
			return fmt.Errorf("image_fallback_models: %v", err)
		}
	}
	return nil
}

func imageFallbackEligible(mc ModelConfig) bool {
	return mc.Tool == toolImage && mc.ToolOption == 0 &&
		len(parseImageFallbackModels(rtCfg().ImageFallbackModels)) > 0
}

func imageFallbackPrompt(prompt string) string {
	return "Generate an image: " + prompt
}

func noteEmitted(fn func(string), emitted *atomic.Bool) func(string) {
	if fn == nil {
		return nil
	}
	return func(s string) {
		emitted.Store(true)
		fn(s)
	}
}

func shouldImageFallback(mc ModelConfig, err error, emitted bool) bool {
	return imageFallbackEligible(mc) && !emitted && errors.Is(err, errUpstreamFailureReply)
}

func imageFallback(ctx context.Context, prompt, latest string, images []pendingUpload, failed *StreamResult, cause error) (string, *StreamResult, error) {
	if failed == nil || failed.AccountID == 0 || !imageFallbackPaid(failed.AccountID, failed.ProxyID) {
		return "", failed, cause
	}
	var notes []string
	fbPrompt := imageFallbackPrompt(prompt)
	fbLatest := imageFallbackPrompt(latest)
	for _, name := range parseImageFallbackModels(rtCfg().ImageFallbackModels) {
		if err := ctx.Err(); err != nil {
			return "", failed, err
		}
		mc, err := imageFallbackModel(name)
		if err != nil {
			notes = append(notes, err.Error())
			continue
		}
		mc.PinAccountID = failed.AccountID
		mc.Upstream = ""
		logf("[image_fallback] gemini-image upstream failed, switching to %s (account #%d)", name, failed.AccountID)
		res, err := generateWithFiles(ctx, fbPrompt, fbLatest, mc, images, nil, nil)
		if err != nil {
			waited, werr := waitForAccountPacing(ctx, err)
			if werr != nil {
				return "", failed, werr
			}
			if waited {
				res, err = generateWithFiles(ctx, fbPrompt, fbLatest, mc, images, nil, nil)
			}
		}
		if err != nil {
			notes = append(notes, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		var arts []MediaArtifact
		for _, a := range res.Artifacts {
			if strings.HasPrefix(a.Mime, "image/") {
				arts = append(arts, a)
			}
		}
		if len(arts) == 0 {
			why := fmt.Sprintf("no image (upstream %q: %q)", res.UpstreamModel, truncate(extractResponseText(res.Raw), 120))
			if res.MediaErr != nil {
				why = fmt.Sprintf("image retrieval failed: %v", res.MediaErr)
			}
			notes = append(notes, name+": "+why)
			continue
		}
		res.Artifacts = arts
		logf("[image_fallback] %s generated image (upstream=%s)", name, res.UpstreamModel)
		return appendArtifactMarkdown(extractResponseText(res.Raw), arts), res, nil
	}
	return "", failed, fmt.Errorf("%w; image fallback failed: %s", cause, strings.Join(notes, "; "))
}
