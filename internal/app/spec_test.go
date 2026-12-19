package app

import (
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/osugodbless/paysplit/internal/platform/clock"
	"github.com/osugodbless/paysplit/internal/platform/config"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

// patterns records registered route patterns.
type patterns []string

func (p *patterns) Handle(pattern string, _ http.Handler) { *p = append(*p, pattern) }
func (p *patterns) HandleFunc(pattern string, _ func(http.ResponseWriter, *http.Request)) {
	*p = append(*p, pattern)
}

type operation struct {
	ID        string          `json:"operationId"`
	Summary   string          `json:"summary"`
	Tags      []string        `json:"tags"`
	Responses map[string]any  `json:"responses"`
	Security  json.RawMessage `json:"security"`
}

type spec struct {
	Swagger     string                          `json:"swagger"`
	BasePath    string                          `json:"basePath"`
	Paths       map[string]map[string]operation `json:"paths"`
	Definitions map[string]any                  `json:"definitions"`
}

func loadSpec(t *testing.T) (spec, []byte) {
	t.Helper()
	raw, err := os.ReadFile("../../api/openapi.json")
	if err != nil {
		t.Fatalf("read the spec (run make docs): %v", err)
	}
	var s spec
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatalf("parse the spec: %v", err)
	}
	return s, raw
}

// Every served route is documented and every documented route is served.
func TestSpecMatchesRoutes(t *testing.T) {
	t.Parallel()
	log := slog.New(slog.DiscardHandler)
	res := httpx.NewResponder(log)
	var served patterns
	register(&served, config.ServerConfig{}, res, nil, mustWire(t, res, log).modules)

	s, _ := loadSpec(t)
	if s.Swagger != "2.0" || s.BasePath != "/" {
		t.Errorf("swagger = %q, basePath = %q, want 2.0 and /", s.Swagger, s.BasePath)
	}
	var documented []string
	ids := map[string]bool{}
	for path, ops := range s.Paths {
		for method, op := range ops {
			route := strings.ToUpper(method) + " " + path
			documented = append(documented, route)
			if op.ID == "" || op.Summary == "" || len(op.Tags) == 0 || len(op.Responses) == 0 {
				t.Errorf("%s needs an @ID, a summary, a tag and its responses", route)
			}
			if ids[op.ID] {
				t.Errorf("operation id %q is used twice", op.ID)
			}
			ids[op.ID] = true
		}
	}
	slices.Sort(served)
	slices.Sort(documented)
	if !slices.Equal(served, documented) {
		t.Errorf("served and documented routes differ (run make docs, annotate new handlers):\nserved:     %q\ndocumented: %q", served, documented)
	}
}

// Every $ref points at a schema the spec defines.
func TestSpecRefsResolve(t *testing.T) {
	t.Parallel()
	s, raw := loadSpec(t)
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			if ref, ok := v["$ref"].(string); ok {
				name, found := strings.CutPrefix(ref, "#/definitions/")
				if _, ok := s.Definitions[name]; !found || !ok {
					t.Errorf("$ref %q does not resolve", ref)
				}
			}
			for _, k := range slices.Sorted(maps.Keys(v)) {
				walk(v[k])
			}
		case []any:
			for _, e := range v {
				walk(e)
			}
		}
	}
	walk(doc)
}

func mustWire(t *testing.T, res *httpx.Responder, log *slog.Logger) wired {
	t.Helper()
	w, err := wire(config.MailConfig{}, config.KYCConfig{}, nil, nil, nil, nil, res, log, nil, clock.System{})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// Every rate-limited route documents its 429.
func TestRateLimitedRoutesDocument429(t *testing.T) {
	t.Parallel()
	s, _ := loadSpec(t)
	for _, r := range rateLimits() {
		method, path, _ := strings.Cut(r.Pattern, " ")
		op, ok := s.Paths[path][strings.ToLower(method)]
		if !ok {
			t.Errorf("rate limit on %s, which the spec doesn't document", r.Pattern)
			continue
		}
		if op.Responses["429"] == nil {
			t.Errorf("%s is rate limited but its spec has no 429", r.Pattern)
		}
	}
}
