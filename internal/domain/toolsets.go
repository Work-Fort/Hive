// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// ErrInvalidToolSet is returned when a tool set or an image report is malformed.
var ErrInvalidToolSet = errors.New("invalid tool set")

// ToolSet names the tools an agent needs. Others build images from it and
// report them; Hive only stores it.
type ToolSet struct {
	Name        string
	Description string
	ToolSetContent
	// Revision starts at 1 and rises when the content changes.
	Revision  int64
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ToolSetContent is what the images of a ToolSet are built from.
type ToolSetContent struct {
	Packages []ToolPackage     `json:"packages,omitempty" yaml:"packages,omitempty" doc:"RPM packages"`
	Binaries []ToolBinary      `json:"binaries,omitempty" yaml:"binaries,omitempty" doc:"Downloaded programs"`
	Env      map[string]string `json:"env,omitempty" yaml:"env,omitempty" doc:"Environment variables of the image; never secrets"`
	Checks   []ToolCheck       `json:"checks,omitempty" yaml:"checks,omitempty" doc:"Scripts that test the built image"`
}

// ToolPackage is an RPM package.
type ToolPackage struct {
	Name   string `json:"name" yaml:"name" doc:"RPM package name"`
	Source string `json:"source,omitempty" yaml:"source,omitempty" doc:"Package source the build knows; absent for its default"`
}

// ToolBinary is a program that is downloaded for each architecture.
type ToolBinary struct {
	Name    string                  `json:"name" yaml:"name" doc:"Program name"`
	Version string                  `json:"version" yaml:"version" doc:"Version, for people"`
	Arch    map[string]ToolDownload `json:"arch" yaml:"arch" doc:"Download by architecture: amd64, arm64"`
}

// ToolDownload is where one architecture's program comes from.
type ToolDownload struct {
	URL    string `json:"url" yaml:"url" doc:"https URL"`
	SHA256 string `json:"sha256" yaml:"sha256" doc:"Checksum of the download"`
	Path   string `json:"path,omitempty" yaml:"path,omitempty" doc:"Program inside the downloaded archive; absent when the download is the program"`
}

// ToolCheck is a script that tests a built image.
type ToolCheck struct {
	Name   string `json:"name" yaml:"name" doc:"Check name"`
	Script string `json:"script" yaml:"script" doc:"Shell script; may have several lines"`
}

// ToolSetImage is one report of an image that was built from a ToolSet.
type ToolSetImage struct {
	ToolSet string
	// SetRevision is the revision of the set that the build read.
	SetRevision int64
	Runtime     string
	NodeID      string
	Image       string
	ReportedBy  string
	ReportedAt  time.Time
	// Failed says why agents could not run the image; empty otherwise.
	Failed string
}

const (
	maxToolSetEntries = 200 // of each kind
	maxToolSetScript  = 16 << 10
	maxToolSetSize    = 256 << 10
	maxToolSetField   = 2048
)

var (
	// A leading dash would be an option, a slash or a colon a path or URL.
	toolPackageRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._+-]{0,127}$`)
	toolNameRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+~-]{0,127}$`)
	toolSHA256Re  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	toolEnvRe     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
)

// hasControl reports whether s has a control character, such as a line break.
func hasControl(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f })
}

// Normalize validates t and brings it into its stored form.
func (t *ToolSet) Normalize() error {
	if len(t.Name) > 64 || !slugRe.MatchString(t.Name) {
		return fmt.Errorf("%w: name must be at most 64 characters and match %s", ErrInvalidToolSet, slugRe)
	}
	if len(t.Description) > maxToolSetField || strings.ContainsRune(t.Description, 0) {
		return fmt.Errorf("%w: description is longer than %d bytes or has a NUL character", ErrInvalidToolSet, maxToolSetField)
	}
	if err := t.normalize(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidToolSet, err)
	}
	return nil
}

func (c *ToolSetContent) normalize() error {
	if max(len(c.Packages), len(c.Binaries), len(c.Env), len(c.Checks)) > maxToolSetEntries {
		return fmt.Errorf("at most %d packages, binaries, env variables and checks are allowed each", maxToolSetEntries)
	}
	seen := map[string]bool{}
	once := func(kind, name string) error {
		if seen[kind+" "+name] {
			return fmt.Errorf("%s %q is listed twice", kind, name)
		}
		seen[kind+" "+name] = true
		return nil
	}
	for _, p := range c.Packages {
		// dnf takes a name that ends in .rpm for a file.
		if !toolPackageRe.MatchString(p.Name) || strings.HasSuffix(strings.ToLower(p.Name), ".rpm") {
			return fmt.Errorf("package %q is not an RPM package name", p.Name)
		}
		if p.Source != "" && (len(p.Source) > 64 || !slugRe.MatchString(p.Source)) {
			return fmt.Errorf("package %q: source must be at most 64 characters and match %s", p.Name, slugRe)
		}
		if err := once("package", p.Name); err != nil {
			return err
		}
	}
	for _, b := range c.Binaries {
		if !toolNameRe.MatchString(b.Name) {
			return fmt.Errorf("binary name %q must match %s", b.Name, toolNameRe)
		}
		if !toolNameRe.MatchString(b.Version) {
			return fmt.Errorf("binary %q: version must match %s", b.Name, toolNameRe)
		}
		if len(b.Arch) == 0 {
			return fmt.Errorf("binary %q has no arch", b.Name)
		}
		for arch, d := range b.Arch {
			if arch != "amd64" && arch != "arm64" {
				return fmt.Errorf("binary %q: arch %q is not amd64 or arm64", b.Name, arch)
			}
			d.SHA256 = strings.ToLower(d.SHA256)
			if err := d.validate(); err != nil {
				return fmt.Errorf("binary %q, %s: %w", b.Name, arch, err)
			}
			b.Arch[arch] = d
		}
		if err := once("binary", b.Name); err != nil {
			return err
		}
	}
	for k, v := range c.Env {
		if !toolEnvRe.MatchString(k) {
			return fmt.Errorf("env name %q must match %s", k, toolEnvRe)
		}
		if k == "PATH" || strings.HasPrefix(k, "LD_") || strings.HasPrefix(k, "ADJUTANT_") || strings.HasPrefix(k, "HIVE_") {
			return fmt.Errorf("env %s must not be set by a tool set", k)
		}
		if len(v) > maxToolSetField || hasControl(v) {
			return fmt.Errorf("env %s: the value is longer than %d bytes or has control characters", k, maxToolSetField)
		}
	}
	for _, k := range c.Checks {
		if !toolNameRe.MatchString(k.Name) {
			return fmt.Errorf("check name %q must match %s", k.Name, toolNameRe)
		}
		if strings.TrimSpace(k.Script) == "" || len(k.Script) > maxToolSetScript || strings.ContainsRune(k.Script, 0) {
			return fmt.Errorf("check %q: the script is empty, longer than %d bytes or has a NUL character", k.Name, maxToolSetScript)
		}
		if err := once("check", k.Name); err != nil {
			return err
		}
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if len(b) > maxToolSetSize {
		return fmt.Errorf("the content is larger than %d bytes", maxToolSetSize)
	}
	return nil
}

func (d ToolDownload) validate() error {
	u, err := url.Parse(d.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || len(d.URL) > maxToolSetField || strings.ContainsAny(d.URL, " \"'\\") {
		// The URL may hold a password, so it is not repeated.
		return errors.New("url must be a plain https URL without user info")
	}
	if !toolSHA256Re.MatchString(d.SHA256) {
		return errors.New("sha256 must be 64 hexadecimal characters")
	}
	if strings.HasPrefix(d.Path, "/") || strings.HasPrefix(d.Path, "-") || strings.Contains(d.Path, "\\") || hasControl(d.Path) ||
		len(d.Path) > maxToolSetField || slices.Contains(strings.Split(d.Path, "/"), "..") {
		return fmt.Errorf("path %q must be relative and must not contain \"..\"", d.Path)
	}
	return nil
}

// Normalize validates the report and brings it into its stored form.
func (i *ToolSetImage) Normalize() error {
	i.Runtime = strings.ToLower(i.Runtime) // as in --runtime-images
	for field, v := range map[string]string{"runtime": i.Runtime, "node_id": i.NodeID, "image": i.Image} {
		if v == "" || len(v) > 512 || strings.HasPrefix(v, "-") || strings.Contains(v, " ") || hasControl(v) {
			return fmt.Errorf("%w: %s is empty, too long or has invalid characters", ErrInvalidToolSet, field)
		}
	}
	if i.SetRevision < 1 {
		return fmt.Errorf("%w: set_revision must be at least 1", ErrInvalidToolSet)
	}
	return nil
}

// CurrentToolSetImages picks the current image of every set, runtime and node
// from reports that are ordered newest first: the latest one that did not fail.
func CurrentToolSetImages(reports []*ToolSetImage) []*ToolSetImage {
	seen := map[[3]string]bool{}
	var out []*ToolSetImage
	for _, i := range reports {
		if key := [3]string{i.ToolSet, i.Runtime, i.NodeID}; i.Failed == "" && !seen[key] {
			seen[key] = true
			out = append(out, i)
		}
	}
	slices.SortFunc(out, func(a, b *ToolSetImage) int {
		return cmp.Or(cmp.Compare(a.ToolSet, b.ToolSet), cmp.Compare(a.Runtime, b.Runtime), cmp.Compare(a.NodeID, b.NodeID))
	})
	return out
}
