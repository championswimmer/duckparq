package storage

import (
	"path/filepath"
	"testing"
)

func TestDuckLakeEngineMemoryDiagnostics(t *testing.T) {
	engine, err := NewDuckLakeEngine(DuckLakeOptions{
		CatalogPath: filepath.Join(t.TempDir(), "catalog.ducklake"),
		DataPath:    filepath.Join(t.TempDir(), "data"),
	})
	if err != nil {
		t.Fatalf("NewDuckLakeEngine: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })

	diagnostics, err := engine.MemoryDiagnostics(t.Context())
	if err != nil {
		t.Fatalf("MemoryDiagnostics: %v", err)
	}
	if diagnostics.MemoryLimit == "" {
		t.Fatal("memory limit is empty")
	}
	if diagnostics.Threads <= 0 {
		t.Fatalf("threads = %d, want positive", diagnostics.Threads)
	}
	if len(diagnostics.ByTag) == 0 {
		t.Fatal("memory diagnostics returned no tags")
	}
	var memoryBytes, temporaryStorageBytes int64
	for _, tag := range diagnostics.ByTag {
		memoryBytes += tag.MemoryUsageBytes
		temporaryStorageBytes += tag.TemporaryStorageBytes
	}
	if diagnostics.MemoryUsageBytes != memoryBytes {
		t.Fatalf("memory total = %d, tag sum = %d", diagnostics.MemoryUsageBytes, memoryBytes)
	}
	if diagnostics.TemporaryStorageBytes != temporaryStorageBytes {
		t.Fatalf("temporary storage total = %d, tag sum = %d", diagnostics.TemporaryStorageBytes, temporaryStorageBytes)
	}
}
