package llm

import "testing"

func TestContextGaugeLifecycle(t *testing.T) {
	g := NewContextGauge(10000)
	if g.Size() != 10000 {
		t.Fatalf("expected 10000, got %d", g.Size())
	}

	g.Append([]LLMMessage{{Role: RoleUser, Content: string(make([]byte, 400))}})
	if g.Size() != 10100 {
		t.Fatalf("expected 10100 after 400-byte append, got %d", g.Size())
	}

	// Zero measurement must not overwrite existing count
	g.Record(0)
	if g.Size() != 10100 {
		t.Fatalf("zero record should not wipe gauge, got %d", g.Size())
	}

	// Ground truth replaces measured + resets appended
	g.Record(12345)
	if g.Size() != 12345 {
		t.Fatalf("expected 12345 after record, got %d", g.Size())
	}

	// Deferral flag
	if g.DeferUsed() {
		t.Fatal("defer should start false")
	}
	g.MarkDeferred()
	if !g.DeferUsed() {
		t.Fatal("defer should be true")
	}

	// Reset re-anchors from prompt estimate and clears defer
	g.Reset([]LLMMessage{{Role: RoleUser, Content: string(make([]byte, 800))}}, "sys", nil)
	if g.DeferUsed() {
		t.Fatal("reset should clear defer")
	}
	if g.Size() != 200 {
		t.Fatalf("expected 200 after reset, got %d", g.Size())
	}
}
