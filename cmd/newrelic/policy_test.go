package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/newrelic/newrelic-cli/internal/policy"
)

// Run the real CLI in a disposable process so Cobra initialization, the SDK,
// log.Fatal and os.Exit are all exercised. Never send a request off-machine.
func TestPolicyChild(t *testing.T) {
	if os.Getenv("NR_TEST_HELPER") != "1" {
		return
	}
	http.DefaultTransport = fakeNetwork{}
	os.Args = append([]string{"newrelic"}, os.Args[3:]...)
	main()
}

type fakeNetwork struct{}

func (fakeNetwork) RoundTrip(req *http.Request) (*http.Response, error) {
	fmt.Fprintln(os.Stderr, "mock network")
	if req.Header.Get("Api-Key") != "test-only" {
		return nil, fmt.Errorf("unexpected key on wire")
	}
	var payload struct {
		Query     string
		Variables map[string]any
	}
	if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
		return nil, err
	}
	if strings.Contains(payload.Query, "nrql(") && payload.Variables["accountId"] != float64(42) {
		return nil, fmt.Errorf("wrong NRQL account")
	}
	if strings.Contains(payload.Query, "entitySearch(") {
		b, _ := json.Marshal(payload.Variables["queryBuilder"])
		if !strings.Contains(string(b), `"key":"accountId","value":"42"`) {
			return nil, fmt.Errorf("missing entity filter")
		}
	}
	const data = `{"data":{"actor":{"account":{"nrql":{"results":[{"count":1}]}},"entitySearch":{"results":{"entities":[]}}}}}`
	return &http.Response{
		StatusCode: 200, Request: req,
		Header: http.Header{"Content-Type": {"application/json"}},
		Body:   io.NopCloser(strings.NewReader(data)),
	}, nil
}

func TestCommandPolicy(t *testing.T) {
	home := t.TempDir()
	write := func(file, data string) string {
		path := filepath.Join(home, file)
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	run := func(code int, network bool, key, envID string, args ...string) {
		t.Helper()
		cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestPolicyChild$", "--"}, args...)...)
		cmd.Env = []string{"NR_TEST_HELPER=1", "HOME=" + home, "USERPROFILE=" + home, "PATH=" + os.Getenv("PATH")}
		if key != "" {
			cmd.Env = append(cmd.Env, "NEW_RELIC_API_KEY="+key)
		}
		if envID != "" {
			cmd.Env = append(cmd.Env, "NEW_RELIC_ACCOUNT_ID="+envID)
		}
		out, err := cmd.CombinedOutput()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != code || strings.Contains(string(out), "mock network") != network || strings.Contains(string(out), "test-only") {
			t.Fatalf("%v: want exit %d, network=%t; got %v, %s", args[:2], code, network, err, out)
		}
	}
	const scoped = "42:test-only"
	nrql := []string{"nrql", "query", "-q", "SELECT count(*) FROM Transaction"}
	run(0, true, scoped, "", nrql...)
	run(0, true, scoped, "42", append(nrql, "-a", "42")...)
	run(2, false, scoped, "42", append(nrql, "--accountId=43")...)
	run(2, false, scoped, "43", append(nrql, "-a", "42")...)
	run(2, false, scoped, "", append(nrql, "-a", "0")...)
	run(2, false, "bad:test-only", "42", nrql...)
	run(2, false, scoped, "", "nerdgraph", "query", `{actor{accounts{id}}}`)
	run(2, false, scoped, "", "apm", "application", "search", "--guid", "opaque")
	run(2, false, scoped, "", "workload", "create", "--scopeAccountIds", "42,43")
	run(0, true, scoped, "", "entity", "search", "--name", "web")
	run(0, true, scoped, "", "apm", "application", "search")
	run(0, true, scoped, "", "workload", "list")
	run(0, true, scoped, "", "synthetics", "monitor", "search")
	run(0, true, scoped, "", "nrql", "droprules")
	run(2, false, scoped, "", "nrql", "history")
	q := write("query.gql", `query Q($target:Int!){actor{account(id:$target){name}}}`)
	v := write("variables.json", `{"target":42}`)
	run(0, true, scoped, "", "nerdgraph", "query", "--queryFile", q, "--variablesFile", v)
	run(2, false, scoped, "", "nerdgraph", "query", "--queryFile", q, "--variablesFile", v, "--variables", `{"target":43}`)
	m := write("write.gql", "# comment\nmutation M { alertsPolicyDelete(accountId:42, id:1){id} }")
	// A broker can supply an opaque key and a separate, visible account ID.
	run(0, true, "test-only", "42", nrql...)
	const other = `{actor{account(id:43){id}}}`
	if policy.ReadOnly {
		run(0, true, "test-only", "42", "entity", "search", "--name", "web")
		run(0, true, "test-only", "42", "nerdgraph", "query", "--queryFile", q, "--variablesFile", v)
		run(2, false, "test-only", "42", "nerdgraph", "query", "--queryFile", q, "--variables", `{"target":43}`)
		run(2, false, "test-only", "42", "nerdgraph", "query", other)
		run(2, false, "test-only", "42", "nerdgraph", "query", `{actor{accounts{id}}}`)
		run(2, false, "test-only", "42", append(nrql, "-a", "43")...)
		run(2, false, "test-only", "42", "nrql", "history")
		for _, id := range []string{"0", "-1", "+1", " 42", "2147483648", "opspile-secret-NEW_RELIC_ACCOUNT_ID"} {
			run(2, false, "test-only", id, "nerdgraph", "query", other)
		}
		run(2, false, "test-only", "", "nerdgraph", "query", "--queryFile", m)
		run(2, false, "test-only", "", "nrql", "query", "-a", "42", "-q", "DELETE FROM Transaction")
		run(2, false, "test-only", "", "events", "post")
		run(2, false, "test-only", "", "profiles", "configure", "--profile", "p", "-y")
		run(2, false, "test-only", "", "diagnose", "validate")
		run(2, false, "test-only", "", "config", "set", "--key", "loglevel", "--value", "Debug")
		run(0, true, "test-only", "", "nerdgraph", "query", `{actor{accounts{id}}}`)
	} else {
		// In the standard build the environment still supplies a default, not a pin.
		run(0, true, "test-only", "42", "nerdgraph", "query", other)
		run(0, true, "test-only", "", "nerdgraph", "query", "--queryFile", m)
		run(0, true, scoped, "", "nerdgraph", "query", "--queryFile", m)
		run(0, true, scoped, "", "nerdstorage", "document", "write", "--scope", "ACCOUNT", "-p", "sample", "-c", "collection", "-d", "doc", "-o", "{}")
		run(2, false, scoped, "", "nerdstorage", "document", "write", "--scope", "USER", "-p", "sample", "-c", "collection", "-d", "doc", "-o", "{}")
		run(2, false, "", "", "profiles", "configure", "--profile", "p", "--apiKey", scoped, "--accountId", "43", "-y")
		run(0, false, "", "", "profile", "add", "--profile", "p", "--apiKey", scoped, "-y")
		run(0, true, "", "", nrql...)
		run(2, false, "", "", append(nrql, "--profile", "p", "-a", "43")...)
	}
}
