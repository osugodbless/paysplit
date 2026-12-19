package app

import (
	"encoding/json"
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type postmanItem struct {
	Name    string        `json:"name"`
	Item    []postmanItem `json:"item"`
	Request *struct {
		Method      string `json:"method"`
		Description string `json:"description"`
		URL         struct {
			Path []string `json:"path"`
		} `json:"url"`
		Auth *struct {
			Type string `json:"type"`
		} `json:"auth"`
	} `json:"request"`
	Event []struct {
		Listen string `json:"listen"`
		Script struct {
			Exec []string `json:"exec"`
		} `json:"script"`
	} `json:"event"`
	Response []struct {
		Name string `json:"name"`
		Code int    `json:"code"`
		Body string `json:"body"`
	} `json:"response"`
}

type postmanCollection struct {
	Item     []postmanItem `json:"item"`
	Variable []struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	} `json:"variable"`
}

var (
	postmanVar       = regexp.MustCompile(`\{\{([A-Za-z0-9_]+)\}\}`)
	documentedStatus = regexp.MustCompile(`pm\.test\('status is documented', \(\) => pm\.expect\(\[([0-9, ]+)\]\)`)
	secretLooking    = regexp.MustCompile(`sk_(live|test)_[A-Za-z0-9]{8,}|pk_(live|test)_[A-Za-z0-9]{8,}|Bearer [A-Za-z0-9._-]{20,}`)
)

// The exported Postman collection has a request for every documented route,
// each with a description, saved examples and a test that knows exactly
// the statuses the spec documents. It only uses defined variables and
// holds no secrets.
func TestPostmanCollectionMatchesSpec(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../postman/paysplit.postman_collection.json")
	if err != nil {
		t.Fatal(err)
	}
	var c postmanCollection
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	if m := secretLooking.Find(raw); m != nil {
		t.Errorf("the collection holds something secret-looking: %.12s...", m)
	}
	defined := map[string]bool{}
	for _, v := range c.Variable {
		defined[v.Key] = true
		if v.Key != "baseUrl" && v.Value != "" {
			t.Errorf("variable %s has a committed value", v.Key)
		}
	}
	for _, name := range postmanVar.FindAllSubmatch(raw, -1) {
		if !defined[string(name[1])] {
			t.Errorf("{{%s}} is used but not defined", name[1])
		}
	}

	s, _ := loadSpec(t)
	seen := map[string]string{}
	for _, folder := range c.Item {
		for _, it := range folder.Item {
			if it.Request == nil {
				t.Errorf("%s/%s is not a request", folder.Name, it.Name)
				continue
			}
			route := it.Request.Method + " /" + strings.Join(it.Request.URL.Path, "/")
			route = postmanVar.ReplaceAllStringFunc(route, func(v string) string { return "{id}" })
			// A route may have several requests, as Run Now does for one
			// salary or all of them.
			seen[route] = it.Name
			method, path, _ := strings.Cut(route, " ")
			op, ok := s.Paths[path][strings.ToLower(method)]
			if !ok {
				t.Errorf("%q (%s) is not in the spec", it.Name, route)
				continue
			}
			checkPostmanRequest(t, it, route, op)
		}
	}
	for path, ops := range s.Paths {
		for method := range ops {
			route := strings.ToUpper(method) + " " + pathParam.ReplaceAllString(path, "{id}")
			if _, ok := seen[route]; !ok {
				t.Errorf("%s is documented but has no Postman request", route)
			}
		}
	}
}

func checkPostmanRequest(t *testing.T, it postmanItem, route string, op operation) {
	t.Helper()
	if strings.TrimSpace(it.Request.Description) == "" {
		t.Errorf("%q has no description", it.Name)
	}
	protected := len(op.Security) > 0 && string(op.Security) != "null"
	authed := it.Request.Auth != nil && it.Request.Auth.Type == "bearer"
	if protected != authed {
		t.Errorf("%q: bearer auth %v, spec says protected %v", it.Name, authed, protected)
	}
	want := slices.Sorted(maps.Keys(op.Responses))
	var script []string
	for _, e := range it.Event {
		if e.Listen == "test" {
			script = append(script, e.Script.Exec...)
		}
	}
	m := documentedStatus.FindStringSubmatch(strings.Join(script, "\n"))
	if m == nil {
		t.Errorf("%q has no 'status is documented' test", it.Name)
	} else {
		var got []string
		for code := range strings.SplitSeq(m[1], ",") {
			got = append(got, strings.TrimSpace(code))
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%q (%s) expects statuses %v, the spec documents %v", it.Name, route, got, want)
		}
	}
	if len(it.Response) == 0 {
		t.Errorf("%q has no saved example", it.Name)
	}
	success := false
	for _, r := range it.Response {
		if op.Responses[strconv.Itoa(r.Code)] == nil {
			t.Errorf("%q example %q is %d, which the spec doesn't document", it.Name, r.Name, r.Code)
		}
		success = success || r.Code < 300
		if r.Body == "" || r.Code == 204 || !strings.HasPrefix(strings.TrimSpace(r.Body), "{") {
			continue
		}
		var env map[string]json.RawMessage
		if err := json.Unmarshal([]byte(r.Body), &env); err != nil {
			t.Errorf("%q example %q: %v", it.Name, r.Name, err)
			continue
		}
		_, data := env["data"]
		_, failed := env["error"]
		if len(env) != 1 || data == (r.Code >= 400) || failed == (r.Code < 400) {
			t.Errorf("%q example %q is not a %d envelope", it.Name, r.Name, r.Code)
		}
	}
	if !success {
		t.Errorf("%q has no success example", it.Name)
	}
}
