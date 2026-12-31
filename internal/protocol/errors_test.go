package protocol

import (
	"testing"
	"unicode/utf8"
)

// TestErrorCodeCatalogIsCompleteAndSorted verifies the public mapping table.
func TestErrorCodeCatalogIsCompleteAndSorted(t *testing.T) {
	specs := ErrorCodeSpecs()
	if len(specs) != 39 {
		t.Fatalf("expected 39 catalog entries, got %d", len(specs))
	}
	previous := ""
	for _, spec := range specs {
		if spec.Code == "" || spec.Message == "" || spec.Category == "" {
			t.Fatalf("incomplete catalog entry: %+v", spec)
		}
		if spec.Code <= previous {
			t.Fatalf("catalog must be strictly sorted by code: %q after %q", spec.Code, previous)
		}
		previous = spec.Code
		// Every default message must be English ASCII text.
		for _, r := range spec.Message {
			if r > utf8.RuneSelf {
				t.Fatalf("error message for %q is not ASCII English: %q", spec.Code, spec.Message)
			}
		}
	}
	// The returned slice must be a copy.
	specs[0].Message = "mutated"
	if ErrorCodeSpecs()[0].Message == "mutated" {
		t.Fatal("ErrorCodeSpecs returned the internal slice")
	}
}

// TestDefaultErrorMessage verifies known and unknown code handling.
func TestDefaultErrorMessage(t *testing.T) {
	if got := DefaultErrorMessage(CodeOutsideWorkspace); got != "The resolved path is outside the workspace root." {
		t.Fatalf("unexpected default message: %q", got)
	}
	if got := DefaultErrorMessage("does_not_exist"); got != "An unknown error occurred." {
		t.Fatalf("unexpected unknown-code message: %q", got)
	}
}
