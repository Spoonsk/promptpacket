package version

import (
	"strings"
	"testing"
)

func TestValidateReleaseTagAcceptsStrictSemverTags(t *testing.T) {
	for _, tag := range []string{
		"v0.1.0",
		"v0.2.0",
		"v1.0.0",
		"v10.20.30",
		"v0.1.1",
		"v0.1.0-rc.1",
		"v0.2.0-rc.1",
		"v0.1.0-alpha",
		"v0.1.0-alpha.beta-2",
		"v0.1.0-0",
		"v0.1.0-rc-1",
		"v0.1.0--rc",
		"v0.1.0--rc.1",
		"v0.1.0-rc-",
		"v0.1.0-rc--1",
		"v0.1.0--",
		"v0.1.0-x.7.z.92",
		"v0.1.0-01a",
	} {
		if err := ValidateReleaseTag(tag); err != nil {
			t.Errorf("ValidateReleaseTag(%q) = %v, want nil", tag, err)
		}
		if !IsReleaseTag(tag) {
			t.Errorf("IsReleaseTag(%q) = false, want true", tag)
		}
	}
}

func TestValidateReleaseTagRejectsInvalidTagsValueFree(t *testing.T) {
	for _, tag := range []string{
		"",
		"v1",
		"v1.2",
		"v1.2.3.4",
		"1.2.3",
		"V0.1.0",
		"v01.2.3",
		"v1.02.3",
		"v1.2.03",
		"v1.2.3+",
		"v1.2.3+build",
		"v0.1.0-rc.1+build.7",
		"v0.1.0-",
		"v0.1.0-01",
		"v0.1.0-rc.01",
		"v0.1.0-rc..1",
		"v0.1.0-rc.",
		"v0.1.0-.rc",
		"v0.1.0-rc/1",
		"v0.1.0-rc_1",
		"v0.1.0-rc.1\n",
		" v0.1.0",
		"v0.1.0 ",
		"main",
		"refs/tags/v0.1.0",
		"release/v0.1.0",
		"v1.2.3-",
	} {
		err := ValidateReleaseTag(tag)
		if err == nil {
			t.Errorf("ValidateReleaseTag(%q) = nil, want error", tag)
			continue
		}
		if IsReleaseTag(tag) {
			t.Errorf("IsReleaseTag(%q) = true, want false", tag)
		}
		if !strings.HasPrefix(err.Error(), "invalid release tag:") {
			t.Errorf("ValidateReleaseTag(%q) error = %q, want value-free invalid-release-tag message", tag, err)
		}
		if tag != "" && strings.Contains(err.Error(), tag) {
			t.Errorf("ValidateReleaseTag(%q) error echoes the input: %q", tag, err)
		}
	}
}

func TestValidateReleaseTagRejectsBuildMetadataExplicitly(t *testing.T) {
	for _, tag := range []string{"v0.1.0+", "v0.1.0+build", "v0.1.0-rc.1+build.7"} {
		err := ValidateReleaseTag(tag)
		if err == nil {
			t.Fatalf("ValidateReleaseTag(%q) = nil, want build-metadata error", tag)
		}
		if !strings.Contains(err.Error(), "build metadata") {
			t.Errorf("ValidateReleaseTag(%q) = %q, want build-metadata reason", tag, err)
		}
		if strings.Contains(err.Error(), tag) {
			t.Errorf("ValidateReleaseTag(%q) error echoes input: %q", tag, err)
		}
	}
}

func TestParseReleaseTagFieldsAndString(t *testing.T) {
	parsed, err := ParseReleaseTag("v0.2.0-rc.1")
	if err != nil {
		t.Fatalf("ParseReleaseTag: %v", err)
	}
	if parsed.Major != 0 || parsed.Minor != 2 || parsed.Patch != 0 {
		t.Errorf("parse fields = %+v, want 0.2.0", parsed)
	}
	if !parsed.IsPrerelease() || len(parsed.Prerelease) != 2 || parsed.Prerelease[0] != "rc" || parsed.Prerelease[1] != "1" {
		t.Errorf("prerelease = %v, want [rc 1]", parsed.Prerelease)
	}
	if got := parsed.String(); got != "v0.2.0-rc.1" {
		t.Errorf("String() = %q, want v0.2.0-rc.1", got)
	}
	stable, err := ParseReleaseTag("v0.1.0")
	if err != nil {
		t.Fatalf("ParseReleaseTag stable: %v", err)
	}
	if stable.IsPrerelease() || stable.String() != "v0.1.0" {
		t.Errorf("stable parse = %+v / %q, want non-prerelease v0.1.0", stable, stable.String())
	}
	if _, err := ParseReleaseTag("0.1.0"); err == nil {
		t.Error("ParseReleaseTag(0.1.0) = nil error, want error")
	}
}

func TestDistributionVersion(t *testing.T) {
	cases := map[string]string{
		"v0.1.0":       "0.1.0",
		"v0.1.1":       "0.1.1",
		"v0.2.0-rc.1":  "0.2.0-rc.1",
		"v1.2.3-alpha": "1.2.3-alpha",
		"v0.1.0--rc.1": "0.1.0--rc.1",
		"v0.1.0-rc--1": "0.1.0-rc--1",
	}
	for tag, want := range cases {
		got, err := DistributionVersion(tag)
		if err != nil {
			t.Errorf("DistributionVersion(%q) error = %v", tag, err)
			continue
		}
		if got != want {
			t.Errorf("DistributionVersion(%q) = %q, want %q", tag, got, want)
		}
	}
	for _, bad := range []string{"0.1.0", "v0.1", "v0.1.0+build", "v01.2.3", "main"} {
		if got, err := DistributionVersion(bad); err == nil {
			t.Errorf("DistributionVersion(%q) = %q, nil; want error", bad, got)
		} else if !strings.HasPrefix(err.Error(), "invalid release tag:") {
			t.Errorf("DistributionVersion(%q) error = %q", bad, err)
		}
	}
}

func TestProductVersionValidation(t *testing.T) {
	for _, valid := range []string{"dev", "v0.1.0", "v0.2.0-rc.1", "v1.0.0"} {
		if err := ValidateProductVersion(valid); err != nil {
			t.Errorf("ValidateProductVersion(%q) = %v, want nil", valid, err)
		}
		if !IsValidProductVersion(valid) {
			t.Errorf("IsValidProductVersion(%q) = false, want true", valid)
		}
	}
	for _, invalid := range []string{"", "0.1.0", "v0.1", "v01.2.3", "v0.1.0+build", "Dev", "dev ", "main"} {
		if err := ValidateProductVersion(invalid); err == nil {
			t.Errorf("ValidateProductVersion(%q) = nil, want error", invalid)
		} else if !strings.HasPrefix(err.Error(), "invalid product version:") {
			t.Errorf("ValidateProductVersion(%q) error = %q", invalid, err)
		}
		if IsValidProductVersion(invalid) {
			t.Errorf("IsValidProductVersion(%q) = true, want false", invalid)
		}
	}
}

func TestCompareReleaseTags(t *testing.T) {
	ordered := []string{
		"v0.1.0-0",
		"v0.1.0-1",
		"v0.1.0-alpha",
		"v0.1.0-alpha.1",
		"v0.1.0-alpha.beta-2",
		"v0.1.0-beta",
		"v0.1.0-rc.1",
		"v0.1.0-rc.2",
		"v0.1.0-rc.10",
		"v0.1.0",
		"v0.1.1",
		"v0.2.0",
		"v1.0.0",
	}
	for i := 0; i < len(ordered); i++ {
		for j := 0; j < len(ordered); j++ {
			got, err := CompareReleaseTags(ordered[i], ordered[j])
			if err != nil {
				t.Fatalf("CompareReleaseTags(%q, %q): %v", ordered[i], ordered[j], err)
			}
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got != want {
				t.Errorf("CompareReleaseTags(%q, %q) = %d, want %d", ordered[i], ordered[j], got, want)
			}
		}
	}
	if _, err := CompareReleaseTags("v0.1.0", "bad"); err == nil {
		t.Error("CompareReleaseTags with invalid tag = nil error, want error")
	}
	if _, err := CompareReleaseTags("bad", "v0.1.0"); err == nil {
		t.Error("CompareReleaseTags with invalid left tag = nil error, want error")
	}
}
