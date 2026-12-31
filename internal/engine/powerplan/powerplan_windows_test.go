//go:build windows

package powerplan

import (
	"strings"
	"testing"
)

func TestListNativeCleanUTF8(t *testing.T) {
	schemes, err := List()
	if err != nil {
		t.Fatalf("List() failed: %v", err)
	}
	if len(schemes) == 0 {
		t.Fatal("expected at least 1 power scheme")
	}
	activeCount := 0
	for _, sc := range schemes {
		t.Logf("scheme: guid=%s name=%q active=%v", sc.GUID, sc.Name, sc.Active)
		if len(sc.GUID) != 36 {
			t.Errorf("invalid GUID length %d: %q", len(sc.GUID), sc.GUID)
		}
		if strings.ContainsRune(sc.Name, '\uFFFD') {
			t.Errorf("replacement char found in scheme name: %q (%s)", sc.Name, sc.GUID)
		}
		if sc.Active {
			activeCount++
		}
	}
	if activeCount != 1 {
		t.Errorf("expected exactly 1 active power scheme, got %d", activeCount)
	}
}
