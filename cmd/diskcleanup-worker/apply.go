package main

import (
	"fmt"
	"strings"
)

func validateApply(hash, action string, confirm bool) error {
	hash = strings.ToUpper(strings.TrimSpace(hash))
	action = strings.ToLower(strings.TrimSpace(action))
	if hash == "" {
		return fmt.Errorf("hash required")
	}
	switch action {
	case "hash", "pause", "erase":
	default:
		return fmt.Errorf("action must be hash, pause, or erase")
	}
	if action == "erase" && !confirm {
		return fmt.Errorf("erase requires confirm:true")
	}
	return nil
}
