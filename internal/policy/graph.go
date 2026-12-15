package policy

import (
	"errors"
	"regexp"
	"strconv"
	"strings"

	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

var (
	ErrGraph   = errors.New("access policy requires one verifiable GraphQL operation")
	ErrNRQL    = errors.New("access policy requires a single read-only NRQL query")
	readStart  = regexp.MustCompile(`(?i)^(SELECT|FROM|SHOW|WITH)\b`)
	writeToken = regexp.MustCompile(`(?i);|\b(DELETE|INSERT|UPDATE|DROP|TRUNCATE|INTO|ALTER|CREATE)\b`)
)

// Conservative subset: NRQL is itself an input language inside a GraphQL
// query. Reject ambiguous statements, including multiple statements.
func checkNRQL(s string) error {
	s = strings.TrimSuffix(strings.TrimSpace(s), ";")
	if !readStart.MatchString(s) || writeToken.MatchString(s) {
		return ErrNRQL
	}
	return nil
}

// checkGraph evaluates the actual document, not the command name, aliases or
// variable names. Reject batches and unknown targets rather than guessing.
func (t Transport) checkGraph(query string, vars map[string]any) error {
	doc, err := parser.ParseQueryWithTokenLimit(&ast.Source{Input: query}, 50000)
	if err != nil || len(doc.Operations) != 1 {
		return ErrGraph
	}
	op := doc.Operations[0]
	if t.ReadOnly && op.Operation != ast.Query {
		return ErrReadOnly
	}
	if op.Operation != ast.Query && op.Operation != ast.Mutation {
		return ErrGraph
	}
	if vars == nil {
		vars = make(map[string]any)
	}
	seen := make(map[string]bool)
	for _, def := range op.VariableDefinitions {
		if seen[def.Variable] {
			return ErrGraph
		}
		seen[def.Variable] = true
		if _, exists := vars[def.Variable]; !exists && def.DefaultValue != nil {
			vars[def.Variable], err = def.DefaultValue.Value(nil)
			if err != nil {
				return ErrGraph
			}
		}
	}
	// Named fragments can be reused in different account contexts. Don't
	// expand arbitrary graphs or accept unverified contexts with a prefix.
	for _, frag := range doc.Fragments {
		if t.Account != 0 {
			return ErrScope
		}
		if err := t.fields(frag.SelectionSet, "fragment", vars); err != nil {
			return err
		}
	}
	return t.fields(op.SelectionSet, string(op.Operation), vars)
}

func (t Transport) fields(set ast.SelectionSet, parent string, vars map[string]any) error {
	for _, selection := range set {
		switch f := selection.(type) {
		case *ast.InlineFragment:
			if err := t.fields(f.SelectionSet, parent, vars); err != nil {
				return err
			}
		case *ast.FragmentSpread:
			if t.Account != 0 {
				return ErrScope
			}
		case *ast.Field:
			args := make(map[string]any, len(f.Arguments))
			for _, arg := range f.Arguments {
				value, err := arg.Value.Value(vars)
				if _, duplicate := args[arg.Name]; duplicate || err != nil {
					return ErrGraph
				}
				args[arg.Name] = value
			}
			// A plain nrql output field (e.g. drop rules) does not execute NRQL.
			if f.Name == "nrql" && len(args) != 0 {
				text, _ := args["query"].(string)
				if err := checkNRQL(text); err != nil {
					return err
				}
			}
			if t.ReadOnly && f.Name == "apiAccess" {
				return ErrReadOnly
			}
			if t.Account != 0 && !t.inScope(parent, f.Name, args) {
				return ErrScope
			}
			if err := t.fields(f.SelectionSet, f.Name, vars); err != nil {
				return err
			}
		default:
			return ErrGraph
		}
	}
	return nil
}

// Literal GraphQL Ints are int64, JSON variables are float64. IDs are bounded
// to 31 bits so comparisons are exact. A list may not include another ID.
func matches(v any, id int) bool {
	return v == int64(id) || v == float64(id)
}

// A secondary target in a filter or input object is not proven safe merely
// because its parent was account-scoped. This includes values from variables.
func hasTarget(value any) bool {
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			if hasTarget(item) {
				return true
			}
		}
	case map[string]any:
		for name, item := range v {
			switch strings.ToLower(name) {
			case "accountid", "accountids", "account", "accounts", "guid", "guids", "entityguid", "entityguids":
				return true
			}
			if hasTarget(item) {
				return true
			}
		}
	}
	return false
}

func (t Transport) inScope(parent, field string, args map[string]any) bool {
	id := t.Account
	switch parent {
	case "query":
		return field == "actor" && len(args) == 0
	case "actor":
		switch field {
		case "account":
			return len(args) == 1 && matches(args["id"], id)
		case "nrql":
			accounts, ok := args["accounts"].([]any)
			delete(args, "accounts")
			return ok && len(accounts) == 1 && matches(accounts[0], id) && !hasTarget(args)
		case "entitySearch":
			// Never accept a free-form entity filter: a user-supplied OR
			// could undo the account constraint. Require a structured tag.
			builder, _ := args["queryBuilder"].(map[string]any)
			tags, _ := builder["tags"].([]any)
			if !t.EntitySearch || len(args) != 1 || len(tags) != 1 {
				return false
			}
			tag, _ := tags[0].(map[string]any)
			return tag["key"] == "accountId" && tag["value"] == strconv.Itoa(id)
		}
		return false
	case "account":
		// Limit entry points into account data. New, unreviewed fields must
		// not implicitly become paths to another account or organization.
		switch field {
		case "id", "name", "__typename", "reportingEventTypes", "alerts", "edge", "aimDataset", "nrql", "nrqlDropRules", "nerdStorage":
		default:
			return false
		}
	case "mutation":
		switch field {
		case "nerdStorageWriteDocument", "nerdStorageDeleteDocument", "nerdStorageDeleteCollection":
			scope, _ := args["scope"].(map[string]any)
			return len(scope) == 2 && scope["Name"] == "ACCOUNT" && scope["ID"] == strconv.Itoa(id)
		case "alertsPolicyCreate", "alertsPolicyUpdate", "alertsPolicyDelete":
			target := args["accountId"]
			delete(args, "accountId")
			return matches(target, id) && !hasTarget(args)
		}
		return false
	}
	// Descendants cannot re-enter another account, actor or global search.
	switch field {
	case "actor", "accounts", "entity", "entitiesByGuids", "entitySearch", "apiAccess", "organization":
		return false
	}
	return !hasTarget(args) && (field != "account" || len(args) == 0)
}
