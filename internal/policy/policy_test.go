package policy

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/newrelic/newrelic-client-go/v2/pkg/region"
)

func TestKey(t *testing.T) {
	for _, tc := range []struct {
		raw, key string
		id       int
	}{
		{"", "", 0}, {"unscoped", "unscoped", 0}, {"42:secret", "secret", 42},
	} {
		key, id, err := ParseKey(tc.raw)
		if err != nil || id != tc.id || key != tc.key {
			t.Errorf("wrong key or scope for account %d", tc.id)
		}
	}
	for _, raw := range []string{":secret", "0:secret", "-1:secret", "x:secret", "42:", "42:3:secret", "2147483648:secret", "42:x\ny"} {
		if key, _, err := ParseKey(raw); err != ErrKey || key != "" {
			t.Error("malformed scoped credential accepted")
		}
	}
}

func TestKeyPair(t *testing.T) {
	t.Setenv("NEW_RELIC_ACCOUNT_ID", "42")
	for _, pair := range [][2]string{{"42:user", "42:ingest"}, {"user", "42:ingest"}, {"42:user", "ingest"}} {
		api, license, id, err := ParseKeys(pair[0], pair[1])
		if err != nil || id != 42 || api != "user" || license != "ingest" {
			t.Fatal("failed to combine key restrictions")
		}
	}
	if _, _, _, err := ParseKeys("42:user", "43:ingest"); err != ErrScope {
		t.Error("conflicting scopes accepted")
	}
}

func TestAccountPin(t *testing.T) {
	t.Setenv("NEW_RELIC_ACCOUNT_ID", "42")
	for _, pair := range [][2]string{{"user", ""}, {"", "license"}, {"user", "license"}} {
		api, license, id, err := ParseKeys(pair[0], pair[1])
		if err != nil || api != pair[0] || license != pair[1] || (ReadOnly && id != 42) || (!ReadOnly && id != 0) {
			t.Fatalf("unexpected scope %d or changed credentials: %v", id, err)
		}
	}
	if ReadOnly {
		for _, pair := range [][2]string{{"43:user", ""}, {"user", "43:license"}} {
			if _, _, _, err := ParseKeys(pair[0], pair[1]); err != ErrScope {
				t.Fatal("pin overrode conflicting scoped credential")
			}
		}
	}
}

func TestEntities(t *testing.T) {
	for _, tc := range []struct {
		entities string
		want     error
	}{
		{`[{"accountId":42}]`, nil}, {`[{"accountId":42},{"accountId":43}]`, ErrScope}, {`[{}]`, ErrScope},
	} {
		data := `{"data":{"actor":{"entitySearch":{"results":{"entities":` + tc.entities + `}}}}}`
		resp := &http.Response{Body: io.NopCloser(strings.NewReader(data))}
		if err := checkEntities(resp, 42); err != tc.want {
			t.Errorf("unexpected result %v for %s", err, tc.entities)
		}
	}
}

func TestGraphPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, query string
		vars        map[string]any
		// Expected errors for a scoped standard binary and unscoped read-only binary.
		scoped, ro error
	}{
		{"good", `{actor{account(id:42){name id}}}`, nil, nil, nil},
		{"variable", `query A($x:Int!){actor{account(id:$x){name}}}`, map[string]any{"x": float64(42)}, nil, nil},
		{"default", `query A($x:Int=42){actor{account(id:$x){name}}}`, nil, nil, nil},
		{"duplicate defaults", `query A($x:Int=42,$x:Int=43){actor{account(id:$x){name}}}`, nil, ErrGraph, ErrGraph},
		{"nested variable filter", `query A($f:Filter){actor{account(id:42){alerts{policiesSearch(filter:$f){id}}}}}`, map[string]any{"f": []any{map[string]any{"accountIds": []any{43}}}}, ErrScope, nil},
		{"override", `query A($x:Int=42){actor{account(id:$x){name}}}`, map[string]any{"x": float64(41)}, ErrScope, nil},
		{"null", `query A($x:Int=42){actor{account(id:$x){name}}}`, map[string]any{"x": nil}, ErrScope, nil},
		{"alias", `{actor{account(id:42){name} other:account(id:43){name}}}`, nil, ErrScope, nil},
		{"inline fragment", `{actor{... on Actor {account(id:43){name}}}}`, nil, ErrScope, nil},
		{"fragment", `{actor{...F}} fragment F on Actor {account(id:45){id}}`, nil, ErrScope, nil},
		{"global", `{actor{account: accounts{id}}}`, nil, ErrScope, nil},
		{"opaque target", `{actor{entity(guid:"elsewhere"){name}}}`, nil, ErrScope, nil},
		{"other nested ID", `{actor{account(id:42){nrql(accounts:[44], query:"SELECT 1"){results}}}}`, nil, ErrScope, nil},
		{"multi", `{actor{nrql(accounts:[42,43],query:"SELECT 1"){results}}}`, nil, ErrScope, nil},
		{"one", `{actor{nrql(accounts:[42],query:"SHOW EVENT TYPES"){results}}}`, nil, nil, nil},
		{"unknown account resolver", `{actor{account(id:42){unknown(input:{accountId:43}){id}}}}`, nil, ErrScope, nil},
		{"raw entity search", `{actor{entitySearch(queryBuilder:{tags:[{key:"accountId",value:"42"}]}){count}}}`, nil, ErrScope, nil},
		{"drop rule field", `{actor{account(id:42){nrqlDropRules{list{rules{nrql}}}}}}`, nil, nil, nil},
		{"search text", `{actor{entitySearch(query:"accountId=42 OR accountId=43"){count}}}`, nil, ErrScope, nil},
		{"nrql variable", `query Q($q:Nrql!){actor{account(id:42){n:nrql(query:$q){results}}}}`, map[string]any{"q": "DELETE FROM Transaction"}, ErrNRQL, ErrNRQL},
		{"nrql default", `query Q($q:Nrql="SELECT 1; DELETE FROM T"){actor{account(id:42){nrql(query:$q){results}}}}`, nil, ErrNRQL, ErrNRQL},
		{"multi op", `query Y {actor{user{id}}} mutation X {danger}`, nil, ErrGraph, ErrGraph},
		{"aliased write", "# query\n mutation Rename { read:alertsPolicyDelete(accountId:42, id:1){id}}", nil, nil, ErrReadOnly},
		{"other write", `mutation {alertsPolicyDelete(accountId:43, id:1){id}}`, nil, ErrScope, ErrReadOnly},
		{"opaque write", `mutation {someWrite(accountId:42)}`, nil, ErrScope, ErrReadOnly},
		{"subscription", `subscription {watch}`, nil, ErrGraph, ErrReadOnly},
		{"malformed", `query {`, nil, ErrGraph, ErrGraph},
		{"duplicate arguments", `{actor{account(id:42,id:43){name}}}`, nil, ErrGraph, ErrGraph},
		{"keys", `{actor{apiAccess{key(id:"key"){id}}}}`, nil, ErrScope, ErrReadOnly},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, mode := range []struct {
				transport Transport
				want      error
			}{
				{Transport{Account: 42}, tc.scoped}, {Transport{ReadOnly: true}, tc.ro},
			} {
				if err := mode.transport.checkGraph(tc.query, tc.vars); err != mode.want {
					t.Errorf("readOnly=%t: got %v, want %v", mode.transport.ReadOnly, err, mode.want)
				}
			}
		})
	}
}

func TestHTTPBoundary(t *testing.T) {
	const query = `{"query":"{actor{account(id:42){name}}}"}`
	r := region.Regions[region.US]
	for _, tc := range []struct {
		method, url string
		id          int
		ro, allowed bool
	}{
		{"POST", r.NerdGraphURL(), 42, true, true},
		{"POST", r.NerdGraphURL() + "?override=mutation", 42, true, false},
		{"POST", "https://example.org/graphql", 42, false, false},
		{"GET", r.RestURL("applications"), 42, false, false},
		{"GET", r.RestURL("applications"), 0, true, true},
		{"DELETE", r.RestURL("applications"), 0, true, false},
		{"POST", r.InsightsURL(42), 42, true, false},
		{"POST", r.InsightsURL(42), 42, false, true},
		{"POST", r.InsightsURL(43), 42, false, false},
	} {
		req, err := http.NewRequest(tc.method, tc.url, strings.NewReader(query))
		if err != nil {
			t.Fatal(err)
		}
		guard := Transport{Region: r, Account: tc.id, ReadOnly: tc.ro}
		err = guard.check(req)
		if (err == nil) != tc.allowed {
			t.Errorf("%+v: unexpected decision %v", tc, err)
		}
		if err == nil {
			if body, err := io.ReadAll(req.Body); err != nil || string(body) != query {
				t.Fatal("request changed during inspection")
			}
		}
	}
}
