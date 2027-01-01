package main

// Manual update check only (user: no auto-check). Reads GitHub Releases
// latest for iamobaydullah/AnsFlow and downloads the AnsFlowSetup*.exe asset.

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const updateAPI = "https://api.github.com/repos/iamobaydullah/AnsFlow/releases/latest"

type updateInfo struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	Notes   string `json:"notes"`
}

type ghRelease struct {
	TagName string `json:"tag_name"`
	Body    string `json:"body"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

func versionNewer(latest, current string) bool {
	parse := func(v string) []int {
		var out []int
		for _, p := range strings.Split(strings.TrimPrefix(strings.TrimSpace(v), "v"), ".") {
			n, _ := strconv.Atoi(p)
			out = append(out, n)
		}
		return out
	}
	l, c := parse(latest), parse(current)
	for i := 0; i < len(l) || i < len(c); i++ {
		var lv, cv int
		if i < len(l) {
			lv = l[i]
		}
		if i < len(c) {
			cv = c[i]
		}
		if lv != cv {
			return lv > cv
		}
	}
	return false
}

func checkUpdate() (*updateInfo, bool, error) {
	client := &http.Client{Timeout: 15 * time.Second}
	req, _ := http.NewRequest("GET", updateAPI, nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "AnsFlow/"+version)
	resp, err := client.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, false, fmt.Errorf("GitHub release not found (HTTP %d)", resp.StatusCode)
	}
	var rel ghRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rel); err != nil {
		return nil, false, fmt.Errorf("Could not read GitHub release: %v", err)
	}
	ver := strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
	if ver == "" {
		return nil, false, fmt.Errorf("Release has no version")
	}
	info := updateInfo{Version: ver, Notes: rel.Body}
	for _, a := range rel.Assets {
		if strings.HasPrefix(a.Name, "AnsFlowSetup") && strings.HasSuffix(a.Name, ".exe") {
			info.URL = a.BrowserDownloadURL
			break
		}
	}
	if info.URL == "" {
		return nil, false, fmt.Errorf("Release has no setup file")
	}
	if !strings.HasPrefix(info.URL, "https://github.com/iamobaydullah/AnsFlow/") {
		return nil, false, fmt.Errorf("Update URL is outside the GitHub repo - blocked for safety")
	}
	return &info, versionNewer(info.Version, version), nil
}

func downloadAndRunUpdate(info *updateInfo) error {
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Get(info.URL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("Setup download failed (HTTP %d)", resp.StatusCode)
	}
	dst := filepath.Join(os.TempDir(), "AnsFlowSetup"+strings.ReplaceAll(info.Version, ".", "_")+".exe")
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, 200<<20))
	f.Close()
	if err != nil || n < 100000 {
		return fmt.Errorf("Setup file did not download correctly (%d bytes)", n)
	}
	logf("update: downloaded %s (%d bytes), launching setup", dst, n)
	cmd := exec.Command(dst)
	cmd.Dir = os.TempDir()
	return cmd.Start()
}
