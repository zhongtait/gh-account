//go:build ignore

// update-gh-pin regenerates internal/ghman/pinned.go: the GitHub CLI release
// that gha installs by default and the SHA-256 of each supported archive.
//
// Usage (from the repository root):
//
//	go run scripts/update-gh-pin.go            # latest gh release
//	go run scripts/update-gh-pin.go 2.97.0     # a specific release
//
// Each digest must appear identically in two places: the GitHub release API
// asset metadata and the release's gh_<version>_checksums.txt. Set GITHUB_TOKEN
// or GH_TOKEN to avoid API rate limits.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"go/format"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
)

const apiBase = "https://api.github.com/repos/cli/cli/releases"

// targets must match releaseTarget and archiveExt in internal/ghman/manager.go.
// TestReleaseArchiveNamesHavePinnedChecksums fails if a supported platform is
// missing from the generated table.
var targets = []string{
	"macOS_amd64.zip",
	"macOS_arm64.zip",
	"linux_amd64.tar.gz",
	"linux_arm64.tar.gz",
	"linux_386.tar.gz",
	"linux_armv6.tar.gz",
	"windows_amd64.zip",
	"windows_arm64.zip",
	"windows_386.zip",
}

var (
	versionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
	sha256Pattern  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	client         = &http.Client{Timeout: 60 * time.Second}
)

type release struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name        string `json:"name"`
		Digest      string `json:"digest"`
		DownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

func main() {
	output := flag.String("o", "internal/ghman/pinned.go", "output file")
	flag.Parse()
	requested := "latest"
	if flag.NArg() > 1 {
		fail("usage: go run scripts/update-gh-pin.go [version|latest]")
	}
	if flag.NArg() == 1 {
		requested = strings.TrimPrefix(strings.TrimSpace(flag.Arg(0)), "v")
	}

	endpoint := apiBase + "/latest"
	if requested != "latest" {
		if !versionPattern.MatchString(requested) {
			fail("invalid version %q; expected MAJOR.MINOR.PATCH", requested)
		}
		endpoint = apiBase + "/tags/v" + requested
	}
	var rel release
	if err := json.Unmarshal(get(endpoint, true), &rel); err != nil {
		fail("parse release metadata: %v", err)
	}
	version := strings.TrimPrefix(rel.TagName, "v")
	if !versionPattern.MatchString(version) {
		fail("release tag %q is not a stable MAJOR.MINOR.PATCH version", rel.TagName)
	}

	apiDigests := map[string]string{}
	checksumURL := ""
	for _, asset := range rel.Assets {
		apiDigests[asset.Name] = strings.TrimPrefix(asset.Digest, "sha256:")
		if asset.Name == "gh_"+version+"_checksums.txt" {
			checksumURL = asset.DownloadURL
		}
	}
	if checksumURL == "" {
		fail("release v%s has no checksums.txt asset", version)
	}
	fileDigests := parseChecksums(get(checksumURL, false))

	checksums := map[string]string{}
	for _, target := range targets {
		name := "gh_" + version + "_" + target
		fromAPI, fromFile := apiDigests[name], fileDigests[name]
		if !sha256Pattern.MatchString(fromAPI) {
			fail("%s: release API has no SHA-256 digest", name)
		}
		if fromAPI != fromFile {
			fail("%s: API digest %s does not match checksums.txt %q", name, fromAPI, fromFile)
		}
		checksums[name] = fromAPI
	}

	source, err := format.Source(render(version, checksums))
	if err != nil {
		fail("format generated code: %v", err)
	}
	if err := os.WriteFile(*output, source, 0o644); err != nil {
		fail("write %s: %v", *output, err)
	}
	fmt.Printf("Pinned GitHub CLI v%s (%d archives) in %s\n", version, len(checksums), *output)
	fmt.Println("Next: compare `gh help` top-level commands with isKnownGHCommand in cmd/root.go, then run go test ./...")
}

func get(url string, api bool) []byte {
	request, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		fail("create request: %v", err)
	}
	if api {
		request.Header.Set("Accept", "application/vnd.github+json")
		request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		for _, name := range []string{"GITHUB_TOKEN", "GH_TOKEN"} {
			if token := strings.TrimSpace(os.Getenv(name)); token != "" {
				request.Header.Set("Authorization", "Bearer "+token)
				break
			}
		}
	}
	response, err := client.Do(request)
	if err != nil {
		fail("GET %s: %v", url, err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		fail("read %s: %v", url, err)
	}
	if response.StatusCode != http.StatusOK {
		fail("GET %s: HTTP %d: %s", url, response.StatusCode, strings.TrimSpace(string(body)))
	}
	return body
}

func parseChecksums(data []byte) map[string]string {
	digests := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 {
			digests[strings.TrimPrefix(fields[1], "*")] = strings.ToLower(fields[0])
		}
	}
	return digests
}

func render(version string, checksums map[string]string) []byte {
	names := make([]string, 0, len(checksums))
	for name := range checksums {
		names = append(names, name)
	}
	sort.Strings(names)
	var b bytes.Buffer
	fmt.Fprintln(&b, "// Code generated by scripts/update-gh-pin.go; DO NOT EDIT.")
	fmt.Fprintln(&b)
	fmt.Fprintln(&b, "package ghman")
	fmt.Fprintln(&b)
	fmt.Fprintln(&b, "// defaultGHVersion is the GitHub CLI release gha installs unless")
	fmt.Fprintln(&b, "// GHA_GH_VERSION selects another one. When it changes, also review the gh")
	fmt.Fprintln(&b, "// top-level command list in isKnownGHCommand (cmd/root.go).")
	fmt.Fprintf(&b, "var defaultGHVersion = %q\n\n", version)
	fmt.Fprintln(&b, "// pinnedChecksums holds the SHA-256 of each official release archive for")
	fmt.Fprintln(&b, "// defaultGHVersion. Verifying against a hash compiled into gha means a")
	fmt.Fprintln(&b, "// compromised or spoofed release endpoint cannot swap the binary, which a")
	fmt.Fprintln(&b, "// checksum file downloaded from that same endpoint would not prevent. Each")
	fmt.Fprintln(&b, "// value matched both the GitHub release API digest and checksums.txt.")
	fmt.Fprintln(&b, "var pinnedChecksums = map[string]string{")
	for _, name := range names {
		fmt.Fprintf(&b, "\t%q: %q,\n", name, checksums[name])
	}
	fmt.Fprintln(&b, "}")
	return b.Bytes()
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "update-gh-pin: "+format+"\n", args...)
	os.Exit(1)
}
