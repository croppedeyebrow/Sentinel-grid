package adapter

import (
	"reflect"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/platform/contracts"
)

// The live feed's published contract. The message schema refers to the read
// contract for its unit and ingest shapes rather than restating them, so both
// resources are registered and a change to the read shape fails here too —
// which is the point: a pushed unit is the same unit.

func liveMessageSchema(t *testing.T) *jsonschema.Schema {
	t.Helper()
	schema, err := contracts.Compile("operational-picture-live-message", "operational-picture")
	if err != nil {
		t.Fatalf("compile live message contract: %v", err)
	}
	return schema
}

func liveExample(t *testing.T, name string) any {
	t.Helper()
	instance, err := contracts.Example(name)
	if err != nil {
		t.Fatalf("read example %s: %v", name, err)
	}
	return instance
}

func TestEveryPublishedLiveMessageMatchesTheContract(t *testing.T) {
	schema := liveMessageSchema(t)

	for _, name := range []string{
		"operational-picture-live-snapshot",
		"operational-picture-live-units",
		"operational-picture-live-ingest",
	} {
		if err := schema.Validate(liveExample(t, name)); err != nil {
			t.Errorf("%s violates the published contract: %v", name, err)
		}
	}
}

func TestThePublishedResyncRequestMatchesItsContract(t *testing.T) {
	schema, err := contracts.Compile("operational-picture-live-request")
	if err != nil {
		t.Fatalf("compile live request contract: %v", err)
	}

	if err := schema.Validate(liveExample(t, "operational-picture-live-resync")); err != nil {
		t.Errorf("the resync example violates the published contract: %v", err)
	}
}

func TestTheSnapshotExampleCarriesThePublishedPicture(t *testing.T) {
	// The snapshot is the read response, wrapped. Letting the two examples
	// drift would let the socket and the endpoint describe different pictures
	// while both looked documented.
	snapshot, ok := liveExample(t, "operational-picture-live-snapshot").(map[string]any)
	if !ok {
		t.Fatal("the snapshot example is not an object")
	}

	if !reflect.DeepEqual(snapshot["picture"], liveExample(t, "operational-picture")) {
		t.Error("the snapshot example's picture differs from the published read example")
	}
}

func TestTheContractRefusesMessagesTheRulesForbid(t *testing.T) {
	schema := liveMessageSchema(t)
	ingest := liveExample(t, "operational-picture-live-ingest")

	units, ok := liveExample(t, "operational-picture-live-units").(map[string]any)
	if !ok {
		t.Fatal("the units example is not an object")
	}

	cases := map[string]any{
		// Nothing is pushed for a change that changed nothing, so an empty
		// list would mean the server broke its own rule.
		"a units message with no unit": replace(units, "units", []any{}),
		// Revisions start at one and never go backwards.
		"revision zero": replace(units, "revision", 0.0),
		// One shape per kind: a client must not have to guess which fields are
		// present.
		"a units message carrying the whole picture": replace(units, "picture", ingest),
		"an unknown kind": replace(units, "kind", "PATCH"),
	}

	for name, instance := range cases {
		if err := schema.Validate(instance); err == nil {
			t.Errorf("%s was accepted by the contract", name)
		}
	}
}

// replace copies a published example with one field changed, so each case
// differs from a valid message in exactly one way.
func replace(example map[string]any, field string, value any) map[string]any {
	copied := make(map[string]any, len(example)+1)
	for key, existing := range example {
		copied[key] = existing
	}
	copied[field] = value
	return copied
}
