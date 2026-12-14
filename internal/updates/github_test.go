package updates

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// atomFeedFor 为隔离服务器构造与 GitHub 公开动态同结构的版本条目。
func atomFeedFor(origin string, versions ...string) string {
	var entries strings.Builder
	for _, version := range versions {
		entries.WriteString(`<entry><link rel="alternate" type="text/html" href="`)
		entries.WriteString(origin + "/" + githubRepository + "/releases/tag/" + version)
		entries.WriteString(`"/></entry>`)
	}
	return `<?xml version="1.0" encoding="UTF-8"?><feed xmlns="http://www.w3.org/2005/Atom">` + entries.String() + `</feed>`
}

// TestGitHubReleaseSourceUsesAtomWithoutGitHubAPI 验证限流场景不调用 REST API，并选择最高测试版本。
func TestGitHubReleaseSourceUsesAtomWithoutGitHubAPI(t *testing.T) {
	var apiCalls, manifestCalls atomic.Int32
	manifest := `{"version":"0.1.0-beta.20","url":"asset-url","signature":"signed"}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + githubRepository + "/releases.atom":
			io.WriteString(w, atomFeedFor("http://"+r.Host, "v0.1.0-beta.9", "v0.1.0-beta.20", "v0.1.0-beta.10"))
		case "/" + githubRepository + "/releases/download/v0.1.0-beta.20/update-darwin-arm64.json":
			manifestCalls.Add(1)
			io.WriteString(w, manifest)
		case "/" + githubRepository + "/releases/download/v0.1.0-beta.20/vela.tar.gz":
			io.WriteString(w, "archive")
		case "/api.github.com/repos/" + githubRepository + "/releases":
			apiCalls.Add(1)
			http.Error(w, "rate limit", http.StatusForbidden)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	source := newGitHubReleaseSourceFor(server.Client(), server.URL, githubRepository, "darwin-arm64")
	body, err := source.Manifest(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	content, err := io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != manifest || manifestCalls.Load() != 1 {
		t.Fatalf("未读取最高版本清单: %s calls=%d", content, manifestCalls.Load())
	}
	archive, err := source.Open(context.Background(), server.URL+"/"+githubRepository+"/releases/download/v0.1.0-beta.20/vela.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	asset, err := io.ReadAll(archive)
	if err != nil || string(asset) != "archive" {
		t.Fatalf("资产内容异常: %q %v", asset, err)
	}
	if apiCalls.Load() != 0 {
		t.Fatalf("更新检查访问了受限 GitHub API %d 次", apiCalls.Load())
	}
}

// TestGitHubReleaseSourceRespectsStableChannel 验证正式版忽略测试版，且没有正式版时返回无更新占位。
func TestGitHubReleaseSourceRespectsStableChannel(t *testing.T) {
	feed := ""
	manifestCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/"+githubRepository+"/releases.atom" {
			io.WriteString(w, feed)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/update-darwin-arm64.json") {
			manifestCalls++
			io.WriteString(w, `{"version":"0.1.0","url":"asset","signature":"signed"}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	source := newGitHubReleaseSourceFor(server.Client(), server.URL, githubRepository, "darwin-arm64")
	feed = atomFeedFor(server.URL, "v0.1.0-beta.20", "v0.1.0")
	body, err := source.Manifest(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	content, _ := io.ReadAll(body)
	body.Close()
	if !strings.Contains(string(content), `"version":"0.1.0"`) || manifestCalls != 1 {
		t.Fatalf("正式版未选择正式发布: %s calls=%d", content, manifestCalls)
	}
	feed = atomFeedFor(server.URL, "v0.1.0-beta.20")
	body, err = source.Manifest(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	content, _ = io.ReadAll(body)
	body.Close()
	if !strings.Contains(string(content), `"version":"0.0.0"`) || manifestCalls != 1 {
		t.Fatalf("无正式版却请求了测试版清单: %s calls=%d", content, manifestCalls)
	}
}

// TestGitHubReleaseSourceRejectsForeignURL 验证动态和清单不能把下载引向其他主机或仓库。
func TestGitHubReleaseSourceRejectsForeignURL(t *testing.T) {
	source := newGitHubReleaseSourceFor(http.DefaultClient, "https://github.com", githubRepository, "darwin-arm64")
	for _, rawURL := range []string{
		"https://example.com/" + githubRepository + "/releases/download/v1/update.json",
		"https://github.com/other/repo/releases/download/v1/update.json",
		"https://github.com/" + githubRepository + "/releases/download/v1/update.json?redirect=https://example.com",
	} {
		if _, err := source.Open(context.Background(), rawURL); err == nil {
			t.Fatalf("接受了外部更新地址: %s", rawURL)
		}
	}
}

// TestSemanticVersionOrdering 验证纯数字版本与测试标识按 SemVer 比较。
func TestSemanticVersionOrdering(t *testing.T) {
	ordered := []string{"v0.1.0-beta.2", "v0.1.0-beta.10", "v0.1.0", "v0.2.0", "v0.10.0"}
	for i := 1; i < len(ordered); i++ {
		previous, ok := parseSemanticVersion(ordered[i-1])
		if !ok {
			t.Fatalf("无法解析 %s", ordered[i-1])
		}
		current, ok := parseSemanticVersion(ordered[i])
		if !ok {
			t.Fatalf("无法解析 %s", ordered[i])
		}
		if compareSemanticVersion(previous, current) >= 0 {
			t.Fatalf("%s 应低于 %s", ordered[i-1], ordered[i])
		}
	}
}
