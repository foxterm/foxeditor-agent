package protocol

import (
	"testing"
	"unicode/utf8"
)

// TestErrorCodeCatalogIsCompleteAndSorted verifies the public mapping table.
func TestErrorCodeCatalogIsCompleteAndSorted(t *testing.T) {
	specs := ErrorCodeSpecs()
	if len(specs) != 38 {
		t.Fatalf("expected 38 catalog entries, got %d", len(specs))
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
	if got := ErrorInfoFor(CodeCanceled); got.Code != CodeCanceled || got.Message != "The request was canceled." {
		t.Fatalf("unexpected ErrorInfoFor result: %+v", got)
	}
}

// TestNewErrorPayloadUsesCatalogDefault verifies an empty message falls back to
// the catalog's English default instead of producing an empty error string.
func TestNewErrorPayloadUsesCatalogDefault(t *testing.T) {
	payload := NewErrorPayload(CodeInvalidRequest, "")
	if payload.OK || payload.Error.Code != CodeInvalidRequest || payload.Error.Message != "The request is invalid." {
		t.Fatalf("unexpected fallback payload: %+v", payload)
	}
	payload = NewErrorPayload(CodeInvalidRequest, "The JSON envelope is malformed.")
	if payload.Error.Message != "The JSON envelope is malformed." {
		t.Fatalf("explicit message was not preserved: %+v", payload)
	}
}
