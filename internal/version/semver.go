package version

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// This file is the single source of truth for release tag and product
// version guardrails. The release workflow validates tags through
// cmd/release-tag, which calls these helpers; docs/release-process.md
// documents the policy.
//
// Release tags are strict semver with a leading "v":
//
//	vMAJOR.MINOR.PATCH[-PRERELEASE]
//
// Components are ASCII decimal digits without leading zeros (except a lone
// "0"). Prerelease identifiers are dot-separated non-empty [0-9A-Za-z-]
// strings; numeric-only identifiers must not have leading zeros; identifiers
// must not start or end with "-" or contain "--" (stricter than the base
// semver identifier grammar). Build metadata ("+...") is not supported and is
// rejected explicitly.

const devVersion = "dev"

var errBuildMetadata = errors.New("invalid release tag: build metadata (+...) is not supported")

// ReleaseTag is a parsed strict release tag.
type ReleaseTag struct {
	Major      int
	Minor      int
	Patch      int
	Prerelease []string
}

// IsPrerelease reports whether the tag carries prerelease identifiers.
func (t ReleaseTag) IsPrerelease() bool {
	return len(t.Prerelease) > 0
}

// String renders the canonical tag string (with the leading "v").
func (t ReleaseTag) String() string {
	core := fmt.Sprintf("v%d.%d.%d", t.Major, t.Minor, t.Patch)
	if len(t.Prerelease) == 0 {
		return core
	}
	return core + "-" + strings.Join(t.Prerelease, ".")
}

// ParseReleaseTag parses and validates a strict release tag. Error messages
// are value-free (they describe the failure category, never the input).
func ParseReleaseTag(tag string) (ReleaseTag, error) {
	var parsed ReleaseTag
	if tag == "" {
		return parsed, errors.New("invalid release tag: empty")
	}
	if strings.Contains(tag, "+") {
		return parsed, errBuildMetadata
	}
	if !strings.HasPrefix(tag, "v") {
		return parsed, errors.New("invalid release tag: must start with 'v' followed by MAJOR.MINOR.PATCH")
	}
	rest := tag[1:]
	core, pre, hasPre := strings.Cut(rest, "-")
	if hasPre {
		identifiers, err := parsePrerelease(pre)
		if err != nil {
			return parsed, err
		}
		parsed.Prerelease = identifiers
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return parsed, errors.New("invalid release tag: core version must be MAJOR.MINOR.PATCH")
	}
	nums := make([]int, 3)
	for i, part := range parts {
		n, err := parseNumericComponent(part)
		if err != nil {
			return parsed, err
		}
		nums[i] = n
	}
	parsed.Major, parsed.Minor, parsed.Patch = nums[0], nums[1], nums[2]
	return parsed, nil
}

func parseNumericComponent(part string) (int, error) {
	if part == "" {
		return 0, errors.New("invalid release tag: core version must be MAJOR.MINOR.PATCH")
	}
	for i := 0; i < len(part); i++ {
		if part[i] < '0' || part[i] > '9' {
			return 0, errors.New("invalid release tag: core version components must be numeric")
		}
	}
	if len(part) > 1 && part[0] == '0' {
		return 0, errors.New("invalid release tag: core version components must not have leading zeros")
	}
	n, err := strconv.Atoi(part)
	if err != nil {
		return 0, errors.New("invalid release tag: core version component out of range")
	}
	return n, nil
}

func parsePrerelease(pre string) ([]string, error) {
	if pre == "" {
		return nil, errors.New("invalid release tag: prerelease suffix must not be empty")
	}
	identifiers := strings.Split(pre, ".")
	for _, id := range identifiers {
		if id == "" {
			return nil, errors.New("invalid release tag: prerelease identifiers must be non-empty and dot-separated")
		}
		if id[0] == '-' || id[len(id)-1] == '-' {
			return nil, errors.New("invalid release tag: prerelease identifiers must not start or end with '-'")
		}
		if strings.Contains(id, "--") {
			return nil, errors.New("invalid release tag: prerelease identifiers must not contain consecutive hyphens")
		}
		allDigits := true
		for i := 0; i < len(id); i++ {
			c := id[i]
			switch {
			case c >= '0' && c <= '9':
			case c >= 'A' && c <= 'Z':
				allDigits = false
			case c >= 'a' && c <= 'z':
				allDigits = false
			case c == '-':
				allDigits = false
			default:
				return nil, errors.New("invalid release tag: prerelease identifiers use only [0-9A-Za-z-]")
			}
		}
		if allDigits && len(id) > 1 && id[0] == '0' {
			return nil, errors.New("invalid release tag: numeric prerelease identifiers must not have leading zeros")
		}
	}
	return identifiers, nil
}

// ValidateReleaseTag returns nil when tag is a strict release tag.
func ValidateReleaseTag(tag string) error {
	_, err := ParseReleaseTag(tag)
	return err
}

// IsReleaseTag reports whether tag is a strict release tag.
func IsReleaseTag(tag string) bool {
	return ValidateReleaseTag(tag) == nil
}

// DistributionVersion maps a release tag to the distribution/package version:
// the tag without its leading "v" (for example "v0.1.0" -> "0.1.0",
// "v0.2.0-rc.1" -> "0.2.0-rc.1"). The npm and pip wrapper packages and config
// pins use this exact version and must stay in parity with the release tag.
func DistributionVersion(tag string) (string, error) {
	if err := ValidateReleaseTag(tag); err != nil {
		return "", err
	}
	return strings.TrimPrefix(tag, "v"), nil
}

// ValidateProductVersion validates the product version stamped into the
// binary, review skill and wrappers: "dev" for source builds, otherwise a
// strict release tag such as "v0.1.0".
func ValidateProductVersion(v string) error {
	if v == devVersion {
		return nil
	}
	if err := ValidateReleaseTag(v); err != nil {
		return fmt.Errorf("invalid product version: must be %q or a release tag: %w", devVersion, err)
	}
	return nil
}

// IsValidProductVersion reports whether v is "dev" or a strict release tag.
func IsValidProductVersion(v string) bool {
	return ValidateProductVersion(v) == nil
}

// CompareReleaseTags compares two strict release tags by semver precedence
// (ignoring nothing: build metadata is unsupported). It returns -1 if a < b,
// 0 if a == b, and +1 if a > b.
func CompareReleaseTags(a, b string) (int, error) {
	ta, err := ParseReleaseTag(a)
	if err != nil {
		return 0, err
	}
	tb, err := ParseReleaseTag(b)
	if err != nil {
		return 0, err
	}
	for _, pair := range [][2]int{{ta.Major, tb.Major}, {ta.Minor, tb.Minor}, {ta.Patch, tb.Patch}} {
		if pair[0] < pair[1] {
			return -1, nil
		}
		if pair[0] > pair[1] {
			return 1, nil
		}
	}
	switch {
	case !ta.IsPrerelease() && !tb.IsPrerelease():
		return 0, nil
	case !ta.IsPrerelease():
		return 1, nil
	case !tb.IsPrerelease():
		return -1, nil
	}
	for i := 0; i < len(ta.Prerelease) && i < len(tb.Prerelease); i++ {
		idA, idB := ta.Prerelease[i], tb.Prerelease[i]
		numA, numB := isNumericIdentifier(idA), isNumericIdentifier(idB)
		switch {
		case numA && numB:
			if c := compareNumericStrings(idA, idB); c != 0 {
				return c, nil
			}
		case numA:
			return -1, nil
		case numB:
			return 1, nil
		default:
			if idA < idB {
				return -1, nil
			}
			if idA > idB {
				return 1, nil
			}
		}
	}
	switch {
	case len(ta.Prerelease) < len(tb.Prerelease):
		return -1, nil
	case len(ta.Prerelease) > len(tb.Prerelease):
		return 1, nil
	}
	return 0, nil
}

func isNumericIdentifier(id string) bool {
	for i := 0; i < len(id); i++ {
		if id[i] < '0' || id[i] > '9' {
			return false
		}
	}
	return len(id) > 0
}

func compareNumericStrings(a, b string) int {
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}
