package agent

import "testing"

func TestTrackVerificationState(t *testing.T) {
	edited := trackVerificationState([]ContentBlock{{Name: "edit"}}, 0, false)
	if !edited {
		t.Fatal("expected edit to mark edited=true")
	}
	edited = trackVerificationState([]ContentBlock{{Name: "bash"}}, 0, edited)
	if edited {
		t.Fatal("expected bash verification to clear edited=false")
	}
}
