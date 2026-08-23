package manager

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"config-center/pkg/types"
)

// RuleKind enumerates the supported validation rule strategies.
const (
	RuleRegex = "regex"
	RuleEnum  = "enum"
	RuleRange = "range"
)

// Validator applies ValidationRules to a bundle's entries. It is stateless:
// rules are read from the store per bundle and validated on demand. The
// manager calls Validate before publishing a version.
type Validator struct{}

// NewValidator returns a stateless Validator.
func NewValidator() *Validator { return &Validator{} }

// Validate runs the given rules against bundle.Configs and returns a result.
// An empty ruleset passes trivially. Each failing key contributes one error
// message; all keys are checked (no short-circuit) so the caller sees every
// problem in one round.
func (Validator) Validate(rules []types.ValidationRule, bundle *types.AppConfig) types.ValidationResult {
	res := types.ValidationResult{OK: true}
	if len(rules) == 0 {
		return res
	}
	byKey := make(map[string]types.ValidationRule, len(rules))
	for _, r := range rules {
		if _, exists := byKey[r.Key]; exists {
			continue
		}
		byKey[r.Key] = r
	}

	for key, rule := range byKey {
		val, present := bundle.Configs[key]
		if rule.Required && !present {
			res.OK = false
			res.Errors = append(res.Errors, msgFor(rule, key)+": required key is missing")
			continue
		}
		if !present {
			continue // optional and absent: skip
		}
		if err := checkRule(rule, key, val.Value); err != "" {
			res.OK = false
			res.Errors = append(res.Errors, err)
		}
	}
	return res
}

// checkRule applies one rule to one value, returning "" on success or a
// human-readable error on failure.
func checkRule(r types.ValidationRule, key, value string) string {
	prefix := msgFor(r, key)
	switch r.Kind {
	case RuleRegex:
		if r.Pattern == "" {
			return ""
		}
		re, err := regexp.Compile(r.Pattern)
		if err != nil {
			return prefix + ": invalid rule pattern (" + err.Error() + ")"
		}
		if !re.MatchString(value) {
			return prefix + ": value does not match pattern " + r.Pattern
		}
	case RuleEnum:
		if len(r.Enum) == 0 {
			return ""
		}
		for _, allowed := range r.Enum {
			if value == allowed {
				return ""
			}
		}
		return prefix + ": value not in allowed set [" + strings.Join(r.Enum, ", ") + "]"
	case RuleRange:
		n, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return prefix + ": value is not numeric"
		}
		if r.Min != nil && n < *r.Min {
			return prefix + fmt.Sprintf(": value %v below min %v", n, *r.Min)
		}
		if r.Max != nil && n > *r.Max {
			return prefix + fmt.Sprintf(": value %v above max %v", n, *r.Max)
		}
	default:
		return prefix + ": unknown rule kind " + r.Kind
	}
	return ""
}

// msgFor returns the rule's custom message or a default "<key>" label, used as
// the prefix for every error line so failures are easy to attribute.
func msgFor(r types.ValidationRule, key string) string {
	if r.Message != "" {
		return r.Message
	}
	return "key " + strconv.Quote(key)
}
