package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/devarispbrown/idea-harness/internal/config"
	"github.com/devarispbrown/idea-harness/internal/model"
)

// probeTimeout bounds each provider probe. doctor is a health command; a slow
// provider must not make it hang.
const probeTimeout = 5 * time.Second

// probeState is what one authenticated probe found.
type probeState int

const (
	probeAccepted      probeState = iota // the provider accepted the key
	probeRejected                        // key invalid / no access / out of credit
	probeNotVerified                     // key set, but the probe could not say
	probeNotApplicable                   // nothing to probe (no key needed)
)

type probeResult struct {
	Provider string
	Field    string
	State    probeState
	Detail   string
}

// doctorProbe is a variable so the package's tests, which run doctor against
// configs naming real providers, never reach a real API.
var doctorProbe = probeProviderKeys

// probeProviderKeys makes one free, authenticated call per provider the
// default model and the coding executor route to: the provider's list-models
// endpoint, which every hosted provider serves without billing. It NEVER makes
// a completion call.
//
// Limit, stated rather than hidden: a list-models call proves the key is valid
// and has access, not that the account has credit. An Anthropic key with a zero
// balance lists models fine and fails on the first message; that case is only
// visible as the classified error on a real call ("Anthropic says the account
// is out of credit"). So a pass here is "key accepted", never "ready to bill".
//
// Only the key this shell can see is probed. A daemon holding a key this shell
// lacks is keyFindings' business, not this probe's.
func probeProviderKeys(ctx context.Context, h config.HarnessConfig, dotEnv map[string]string) []probeResult {
	targets := map[string]string{} // provider -> field, default_model wins
	for _, f := range []struct{ spec, field string }{
		{h.DefaultModel, "default_model"},
		{h.Executor.Model, "executor.model"},
	} {
		if p, _ := config.ParseModelSpec(f.spec); p != "" {
			if _, seen := targets[p]; !seen {
				targets[p] = f.field
			}
		}
	}
	names := make([]string, 0, len(targets))
	for n := range targets {
		names = append(names, n)
	}
	sort.Strings(names)

	results := make([]probeResult, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = probeOne(ctx, name, targets[name], h.Providers[name], dotEnv)
		}()
	}
	wg.Wait()
	return results
}

func probeOne(ctx context.Context, name, field string, pc config.ProviderConfig, dotEnv map[string]string) probeResult {
	res := probeResult{Provider: name, Field: field}
	typ, base, keyEnv := config.ResolveProvider(name, pc)
	if keyEnv == "" {
		res.State = probeNotApplicable
		return res
	}
	if err := config.ValidateProvider(name, pc); err != nil || base == "" {
		// Refused or endpoint-less entries are reported by config validation;
		// sending the key somewhere the registry would refuse is not on offer.
		res.State = probeNotApplicable
		return res
	}
	key := os.Getenv(keyEnv)
	if key == "" {
		key = dotEnv[keyEnv]
	}
	if key == "" {
		res.State = probeNotApplicable // keyFindings reports a missing key
		return res
	}
	if name == "openrouter" {
		// Its /models is public, so any key "lists models". GET /key is the
		// authenticated, free endpoint that judges the key.
		pctx, cancel := context.WithTimeout(ctx, probeTimeout)
		defer cancel()
		return probeKeyEndpoint(pctx, res, base+"/key", key)
	}
	var lister model.ModelLister
	switch typ {
	case config.ProviderAnthropic:
		lister = model.NewAnthropic(key, base)
	case config.ProviderGemini:
		lister = model.NewGemini(key, base)
	default:
		lister = model.NewOpenAICompat(name, key, base)
	}
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	_, err := lister.ListModels(pctx)
	var pe *model.ProviderError
	switch {
	case err == nil:
		res.State = probeAccepted
	case errors.As(err, &pe) && (pe.Kind == model.ErrKindAuth || pe.Kind == model.ErrKindBilling):
		res.State = probeRejected
		res.Detail = err.Error()
	case errors.As(err, &pe) && pe.Kind == model.ErrKindNotFound:
		res.State = probeNotVerified
		res.Detail = "this endpoint has no model list to check the key against"
	default:
		res.State = probeNotVerified
		if pctx.Err() != nil {
			res.Detail = fmt.Sprintf("no answer within %s", probeTimeout)
		} else {
			res.Detail = err.Error()
		}
	}
	return res
}

// probeKeyEndpoint judges a key with a free authenticated GET.
func probeKeyEndpoint(ctx context.Context, res probeResult, url, key string) probeResult {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		res.State, res.Detail = probeNotVerified, err.Error()
		return res
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		res.State = probeNotVerified
		if ctx.Err() != nil {
			res.Detail = fmt.Sprintf("no answer within %s", probeTimeout)
		} else {
			res.Detail = "could not reach the provider"
		}
		return res
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK:
		res.State = probeAccepted
	case resp.StatusCode == http.StatusUnauthorized:
		res.State, res.Detail = probeRejected, fmt.Sprintf("%s rejected the API key (status %d)", res.Provider, resp.StatusCode)
	default:
		res.State, res.Detail = probeNotVerified, fmt.Sprintf("status %d from the key endpoint", resp.StatusCode)
	}
	return res
}

// renderProbes prints the results and returns an error when a key was refused.
func renderProbes(results []probeResult, stdout io.Writer) error {
	var failed []string
	for _, r := range results {
		switch r.State {
		case probeAccepted:
			fmt.Fprintln(stdout, ok("✓ key")+" "+muted(r.Provider+" ("+r.Field+"): accepted — credit balance is not visible to this check"))
		case probeRejected:
			fmt.Fprintln(stdout, errText("✗ key")+" "+muted(r.Provider+" ("+r.Field+"): ")+r.Detail)
			failed = append(failed, r.Provider)
		case probeNotVerified:
			fmt.Fprintln(stdout, muted("• key "+r.Provider+" ("+r.Field+"): set, not verified — "+r.Detail))
		}
	}
	if len(failed) > 0 {
		return errorf(kindConfigInvalid, "the API key for %v was refused by the provider; see above", failed)
	}
	return nil
}
