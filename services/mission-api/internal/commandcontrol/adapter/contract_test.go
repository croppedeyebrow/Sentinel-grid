// Package adapter will expose Command & Control over HTTP. For now it holds
// the contract tests: the published schemas and examples are verified here
// before any handler exists, so the shape the console is written against and
// the shape the service will answer with are agreed up front.
package adapter

import (
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/commandcontrol/domain"
	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/platform/contracts"
)

func schemaFor(t *testing.T, name string, also ...string) *jsonschema.Schema {
	t.Helper()
	schema, err := contracts.Compile(name, also...)
	if err != nil {
		t.Fatalf("compile %s: %v", name, err)
	}
	return schema
}

func example(t *testing.T, name string) any {
	t.Helper()
	instance, err := contracts.Example(name)
	if err != nil {
		t.Fatalf("read example %s: %v", name, err)
	}
	return instance
}

func TestEveryPublishedExampleMatchesItsSchema(t *testing.T) {
	cases := []struct {
		schema  string
		example string
		also    []string
	}{
		{"command-control", "command-control", nil},
		{"control-session", "control-session", nil},
		{"patrol-command-create-request", "patrol-command-create-request", []string{"command-control"}},
		{"patrol-command-transition-request", "patrol-command-transition-request", nil},
		{"api-error", "command-control-refusal", nil},
	}

	for _, current := range cases {
		if err := schemaFor(t, current.schema, current.also...).Validate(example(t, current.example)); err != nil {
			t.Errorf("%s violates %s: %v", current.example, current.schema, err)
		}
	}
}

func TestThePublishedVocabularyMatchesTheDomain(t *testing.T) {
	// A code the domain can produce but the contract does not publish is a
	// refusal a client cannot handle; one the contract publishes but nothing
	// emits is a promise. Both have bitten this project before, so the two
	// lists are compared rather than kept in step by eye.
	kinds := enumOf(t, "command-control", "orderKind")
	for _, kind := range domain.Kinds {
		if !kinds[string(kind)] {
			t.Errorf("order %s is not in the published vocabulary", kind)
		}
	}
	if len(kinds) != len(domain.Kinds) {
		t.Errorf("published orders = %v, want exactly the domain's %v", keys(kinds), domain.Kinds)
	}

	statuses := enumOf(t, "command-control", "commandStatus")
	for _, status := range []domain.Status{
		domain.StatusRequested, domain.StatusApproved, domain.StatusDispatched,
		domain.StatusAcknowledged, domain.StatusCompleted, domain.StatusFailed,
		domain.StatusExpired, domain.StatusCancelled,
	} {
		if !statuses[string(status)] {
			t.Errorf("status %s is not in the published vocabulary", status)
		}
	}

	effects := enumOf(t, "command-control", "effect")
	for _, effect := range []domain.Effect{
		domain.EffectPending, domain.EffectConfirmed, domain.EffectNotObserved, domain.EffectUnknown,
	} {
		if !effects[string(effect)] {
			t.Errorf("effect %s is not in the published vocabulary", effect)
		}
	}

	gaps := enumOf(t, "command-control", "evidenceGap")
	for _, gap := range []domain.Gap{
		domain.GapSilent, domain.GapStalePosition, domain.GapIncompleteStream, domain.GapTooEarly,
	} {
		if !gaps[string(gap)] {
			t.Errorf("gap %s is not in the published vocabulary", gap)
		}
	}
}

func TestTheContractRefusesWhatTheRulesForbid(t *testing.T) {
	schema := schemaFor(t, "command-control")
	picture, ok := example(t, "command-control").(map[string]any)
	if !ok {
		t.Fatal("the example is not an object")
	}

	cases := map[string]func(map[string]any){
		// Countdowns are measured against the server's judgement time, so it
		// is not optional.
		"no generatedAt": func(instance map[string]any) { delete(instance, "generatedAt") },
		// The console tells the operator what it is waiting for.
		"no observation window": func(instance map[string]any) {
			delete(instance, "observationWindowSeconds")
		},
		// A verdict without its reasons is unactionable.
		"a command without its evidence gaps": func(instance map[string]any) {
			commands, _ := instance["commands"].([]any)
			first, _ := commands[0].(map[string]any)
			delete(first, "evidenceGaps")
		},
		// Whether an order can still be withdrawn is the platform's judgement.
		"a command without cancellable": func(instance map[string]any) {
			commands, _ := instance["commands"].([]any)
			first, _ := commands[0].(map[string]any)
			delete(first, "cancellable")
		},
		// An order with no deadline would be executed by a unit that
		// reconnects hours later.
		"a command without a deadline": func(instance map[string]any) {
			commands, _ := instance["commands"].([]any)
			first, _ := commands[0].(map[string]any)
			delete(first, "validUntil")
		},
		"an unknown effect": func(instance map[string]any) {
			commands, _ := instance["commands"].([]any)
			first, _ := commands[0].(map[string]any)
			first["effect"] = "PROBABLY"
		},
		"an order the platform does not know": func(instance map[string]any) {
			units, _ := instance["units"].([]any)
			first, _ := units[0].(map[string]any)
			first["allowedOrders"] = []any{"LAND"}
		},
		"a control state that is neither free nor held": func(instance map[string]any) {
			units, _ := instance["units"].([]any)
			first, _ := units[0].(map[string]any)
			control, _ := first["control"].(map[string]any)
			control["state"] = "MAYBE"
		},
	}

	for name, break_ := range cases {
		instance := clone(picture)
		break_(instance)
		if err := schema.Validate(instance); err == nil {
			t.Errorf("%s was accepted by the contract", name)
		}
	}
}

func TestTheCreateRequestBoundsTheDeadline(t *testing.T) {
	schema := schemaFor(t, "patrol-command-create-request", "command-control")

	for name, value := range map[string]any{
		"zero":        0.0,
		"negative":    -5.0,
		"an hour":     4000.0,
		"not a count": "60",
	} {
		instance := map[string]any{
			"unitId":          "unit-1",
			"kind":            "HOLD",
			"validForSeconds": value,
		}
		if err := schema.Validate(instance); err == nil {
			t.Errorf("a deadline of %s was accepted", name)
		}
	}
}

// enumOf reads the values a published definition allows, from the schema file
// itself rather than from a compiled copy.
func enumOf(t *testing.T, schemaName, definition string) map[string]bool {
	t.Helper()

	document, err := contracts.SchemaDocument(schemaName)
	if err != nil {
		t.Fatalf("read schema %s: %v", schemaName, err)
	}
	root, ok := document.(map[string]any)
	if !ok {
		t.Fatalf("schema %s is not an object", schemaName)
	}
	defs, ok := root["$defs"].(map[string]any)
	if !ok {
		t.Fatalf("schema %s publishes no definitions", schemaName)
	}
	entry, ok := defs[definition].(map[string]any)
	if !ok {
		t.Fatalf("schema %s publishes no %s", schemaName, definition)
	}
	listed, ok := entry["enum"].([]any)
	if !ok {
		t.Fatalf("%s is not an enumeration", definition)
	}

	values := make(map[string]bool, len(listed))
	for _, value := range listed {
		text, ok := value.(string)
		if !ok {
			t.Fatalf("%s has a non-string value %v", definition, value)
		}
		values[text] = true
	}
	return values
}

func keys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	return out
}

func clone(instance map[string]any) map[string]any {
	copied := make(map[string]any, len(instance))
	for key, value := range instance {
		switch typed := value.(type) {
		case map[string]any:
			copied[key] = clone(typed)
		case []any:
			list := make([]any, 0, len(typed))
			for _, item := range typed {
				if inner, ok := item.(map[string]any); ok {
					list = append(list, clone(inner))
					continue
				}
				list = append(list, item)
			}
			copied[key] = list
		default:
			copied[key] = value
		}
	}
	return copied
}
