package luatogo

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Benchmarks running the Lua programs in testdata/bench (one per typical
// workload). Run with: go test -run XXX -bench . -benchmem
func BenchmarkLua(b *testing.B) {
	files, _ := filepath.Glob("testdata/bench/*.lua")
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			b.Fatal(err)
		}
		name := strings.TrimSuffix(filepath.Base(f), ".lua")
		b.Run(name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				L := New()
				L.Stdout = io.Discard
				if _, err := L.DoChunk(string(src), "@"+f); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
