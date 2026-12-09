package tools

import (
	"context"
	"encoding/json"
	"testing"
)

func TestValidateJSONSchema(t *testing.T) {
	schema, err := ParseJSONSchema(`{
		"type":"object",
		"required":["summary","confidence"],
		"properties":{
			"summary":{"type":"string"},
			"confidence":{"type":"number"},
			"files":{"type":"array","items":{"type":"string"}}
		}
	}`)
	if err != nil {
		t.Fatal(err)
	}
	var good any
	if err := json.Unmarshal([]byte(`{"summary":"ok","confidence":0.9,"files":["a.go"]}`), &good); err != nil {
		t.Fatal(err)
	}
	if err := ValidateJSONSchema(good, schema); err != nil {
		t.Fatalf("valid output rejected: %v", err)
	}

	var missing any
	_ = json.Unmarshal([]byte(`{"summary":"ok"}`), &missing)
	if err := ValidateJSONSchema(missing, schema); err == nil {
		t.Fatal("expected missing-field error")
	}

	var wrongType any
	_ = json.Unmarshal([]byte(`{"summary":1,"confidence":"high"}`), &wrongType)
	if err := ValidateJSONSchema(wrongType, schema); err == nil {
		t.Fatal("expected type error")
	}
}

func TestParseJSONSchemaInvalid(t *testing.T) {
	if _, err := ParseJSONSchema("not json"); err == nil {
		t.Fatal("expected parse error")
	}
}

type repairCountingBridge struct {
	*mockSessionBridge
	calls   int
	replied string
}

func (r *repairCountingBridge) RepairStructuredOutput(ctx context.Context, rawOutput string, schemaStr string, validationErr string) (string, error) {
	r.calls++
	return r.replied, nil
}

func TestExtractJSONAndValidateRepair(t *testing.T) {
	// ExtractJSON handles prose + markdown fences and balanced embedded objects.
	raw := "Here is the result:\n```json\n{\"summary\":\"done\",\"confidence\":0.95}\n```\nHope this helps!"
	extracted, err := ExtractJSON(raw)
	if err != nil {
		t.Fatalf("ExtractJSON fenced failed: %v", err)
	}
	if extracted != `{"summary":"done","confidence":0.95}` {
		t.Fatalf("unexpected extracted JSON: %s", extracted)
	}

	prose := `Result is {"summary":"ok","confidence":1} end.`
	extracted2, err := ExtractJSON(prose)
	if err != nil || extracted2 != `{"summary":"ok","confidence":1}` {
		t.Fatalf("ExtractJSON prose failed: %v %q", err, extracted2)
	}

	schemaStr := `{"type":"object","required":["summary","confidence"],"properties":{"summary":{"type":"string"},"confidence":{"type":"number"}}}`

	// Case 1: Invalid JSON -> 1x repair succeeds.
	b := &repairCountingBridge{
		mockSessionBridge: &mockSessionBridge{},
		replied:           `{"summary":"repaired","confidence":0.99}`,
	}
	res := map[string]any{}
	validateAndRepairStructuredOutput(context.Background(), b, res, "not valid json", schemaStr)
	if b.calls != 1 {
		t.Fatalf("expected exactly 1 repair call, got %d", b.calls)
	}
	if res["structured_output_valid"] != true || res["structured_output_repaired"] != true {
		t.Fatalf("expected repaired valid output, got %#v", res)
	}

	// Case 2: Repair still invalid -> stops at max 1x repair, never retries a 2nd time.
	b2 := &repairCountingBridge{
		mockSessionBridge: &mockSessionBridge{},
		replied:           `{"summary":"missing confidence"}`,
	}
	res2 := map[string]any{}
	validateAndRepairStructuredOutput(context.Background(), b2, res2, `{"summary":123}`, schemaStr)
	if b2.calls != 1 {
		t.Fatalf("expected max 1 repair call, got %d", b2.calls)
	}
	if res2["structured_output_valid"] != false {
		t.Fatalf("expected structured_output_valid=false, got %#v", res2)
	}
}
