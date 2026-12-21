package password

import (
	_ "embed"
	"strings"
	"unicode/utf8"
)

// Length limits, in characters.
const (
	MinLength = 8
	MaxLength = 128
)

// Policy rule names, used as the "rule" of a validation error.
const (
	RuleMin    = "min"
	RuleMax    = "max"
	RuleCommon = "common"
)

// PolicyError explains why a password was rejected. Message is safe to show.
type PolicyError struct {
	Rule    string
	Message string
}

func (e *PolicyError) Error() string { return "password policy: " + e.Rule }

//go:embed common.txt
var commonList string

var common = func() map[string]struct{} {
	m := map[string]struct{}{}
	for _, line := range strings.Split(commonList, "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			m[strings.ToLower(line)] = struct{}{}
		}
	}
	return m
}()

// Validate checks pw against the policy: 8 to 128 characters and not a
// commonly used password. There are no composition rules.
func Validate(pw string) error {
	n := utf8.RuneCountInString(pw)
	switch {
	case n < MinLength:
		return &PolicyError{Rule: RuleMin, Message: "Must be at least 8 characters."}
	case n > MaxLength:
		return &PolicyError{Rule: RuleMax, Message: "Must be at most 128 characters."}
	}
	if _, bad := common[strings.ToLower(pw)]; bad {
		return &PolicyError{Rule: RuleCommon, Message: "This password is too common. Choose a less predictable one."}
	}
	return nil
}
