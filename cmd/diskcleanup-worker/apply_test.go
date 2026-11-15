package main

import "testing"

func TestValidateApply_eraseRequiresConfirm(t *testing.T) {
	if err := validateApply("abc", "erase", false); err == nil {
		t.Fatal("expected confirm error")
	}
	if err := validateApply("abc", "erase", true); err != nil {
		t.Fatal(err)
	}
	if err := validateApply("abc", "hash", false); err != nil {
		t.Fatal(err)
	}
	if err := validateApply("", "pause", false); err == nil {
		t.Fatal("expected hash required")
	}
	if err := validateApply("abc", "erase_data", true); err == nil {
		t.Fatal("erase_data must be rejected")
	}
}
