package capture

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// Flux reports several objects within one millisecond.
func TestSameTimeAndName(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Go(func() {
			n := strconv.Itoa(i)
			if err := Body(dir, "flux", "event", map[string]string{"X-Number": n}, []byte(n)); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	bodies, _ := filepath.Glob(filepath.Join(dir, "flux", "*.json"))
	seen := map[string]bool{}
	for _, f := range bodies {
		body, _ := os.ReadFile(f)
		headers, _ := os.ReadFile(strings.TrimSuffix(f, ".json") + ".headers")
		if string(headers) != "X-Number: "+string(body)+"\n" {
			t.Errorf("%s has the headers of another: %s", f, headers)
		}
		seen[string(body)] = true
	}
	if len(seen) != 50 {
		t.Errorf("%d of 50 are left", len(seen))
	}
}
