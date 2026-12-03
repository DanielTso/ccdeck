package tui

import "testing"

func TestDefaultKeysHaveNoConflicts(t *testing.T) {
	km, err := newKeyMap(nil)
	if err != nil {
		t.Fatalf("newKeyMap(nil): %v", err)
	}
	if err := km.checkConflicts(nil); err != nil {
		t.Fatalf("checkConflicts(nil): %v", err)
	}
	if got := len(Actions()); got != 49 {
		t.Fatalf("Actions() = %d, want 49", got)
	}
}
