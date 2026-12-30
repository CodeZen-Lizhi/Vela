package updates

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// releaseSectionFor 为隔离服务器构造与 GitHub Releases HTML 同结构的发布卡片。
func releaseSectionFor(tag string, prerelease bool) string {
	badge := ""
	if prerelease {
		badge = `<span class="Label Label--warning">Pre-release</span>`
	}
	return `<section data-release-anchor="release-` + tag + `"><h2><a href="/` + githubRepository + `/releases/tag/` + tag + `">Vela ` + tag + `</a></h2>` + badge + `</section>`
}

// releasesPageFor 包装为带标题与可选下一页链接的公开 Releases HTML 页面。
func releasesPageFor(nextPage int, sections ...string) string {
	next := ""
	if nextPage > 0 {
		next = fmt.Sprintf(`<a rel="next" href="/%s/releases?page=%d">Next</a>`, githubRepository, nextPage)
	}
	return `<html><head><title>Releases · CodeZen-Lizhi/Vela</title></head><body>` + strings.Join(sections, "\n") + next + `</body></html>`
}

// TestGitHubReleaseSourceSelectsHighestVersionWithoutAPI 验证按语义版本号而非页面顺序选最高版本，且不调用 REST API。
func TestGitHubReleaseSourceSelectsHighestVersionWithoutAPI(t *testing.T) {
	var apiCalls, manifestCalls atomic.Int32
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/"+githubRepository+"/releases":
			if r.URL.Query().Get("page") == "2" {
				io.WriteString(w, releasesPageFor(0, releaseSectionFor("v0.1.0-beta.19", true), releaseSectionFor("v0.1.0-beta.21", true)))
				return
			}
			io.WriteString(w, releasesPageFor(2,
				releaseSectionFor("v0.1.0-beta.20", true),
				releaseSectionFor("windows-preview-0.1.0-beta.99", true),
				releaseSectionFor("v0.1.0-beta.9", true),
			))
		case strings.HasPrefix(r.URL.Path, "/api.github.com/"):
			apiCalls.Add(1)
			http.Error(w, "rate limit", http.StatusForbidden)
		case r.URL.Path == "/"+githubRepository+"/releases/download/v0.1.0-beta.21/update-darwin-arm64.json":
			manifestCalls.Add(1)
			_, _ = io.WriteString(w, `{"version":"0.1.0-beta.21","url":"`+server.URL+`/`+githubRepository+`/releases/download/v0.1.0-beta.21/vela.tar.gz","signature":"signed"}`)
		case r.URL.Path == "/"+githubRepository+"/releases/download/v0.1.0-beta.21/vela.tar.gz":
			_, _ = io.WriteString(w, "archive")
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
	if !strings.Contains(string(content), `"version":"0.1.0-beta.21"`) || manifestCalls.Load() != 1 {
		t.Fatalf("未选择跨页最高版本: %s calls=%d", content, manifestCalls.Load())
	}
	archive, err := source.Open(context.Background(), server.URL+"/"+githubRepository+"/releases/download/v0.1.0-beta.21/vela.tar.gz")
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

// TestGitHubReleaseSourceRespectsStableChannel 验证正式版排除 GitHub Pre-release 标记与预发布版本号，无正式版时不请求测试包。
func TestGitHubReleaseSourceRespectsStableChannel(t *testing.T) {
	feed := ""
	manifestCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/"+githubRepository+"/releases" {
			_, _ = io.WriteString(w, feed)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/update-darwin-arm64.json") {
			manifestCalls++
			_, _ = io.WriteString(w, `{"version":"0.1.0","url":"asset","signature":"signed"}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	source := newGitHubReleaseSourceFor(server.Client(), server.URL, githubRepository, "darwin-arm64")
	// GitHub Pre-release 标记与 SemVer 后缀任一命中都视为预发布。
	feed = releasesPageFor(0, releaseSectionFor("v1.0.0-beta.1", false), releaseSectionFor("v2.0.0", true), releaseSectionFor("v0.9.0", false))
	body, err := source.Manifest(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	content, _ := io.ReadAll(body)
	body.Close()
	if !strings.Contains(string(content), `"version":"0.1.0"`) || manifestCalls != 1 {
		t.Fatalf("正式版未正确选择 v0.9.0 清单: %s calls=%d", content, manifestCalls)
	}
	feed = releasesPageFor(0, releaseSectionFor("v0.1.0-beta.20", true))
	source = newGitHubReleaseSourceFor(server.Client(), server.URL, githubRepository, "darwin-arm64")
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

// TestGitHubReleaseSourceDoesNotFallbackOnTransientError 验证最高版本清单网络/5xx 失败时不静默回退到较低版本。
func TestGitHubReleaseSourceDoesNotFallbackOnTransientError(t *testing.T) {
	lowerRequested := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + githubRepository + "/releases":
			_, _ = io.WriteString(w, releasesPageFor(0, releaseSectionFor("v0.1.0-beta.20", true), releaseSectionFor("v0.1.0-beta.10", true)))
		case "/" + githubRepository + "/releases/download/v0.1.0-beta.20/update-darwin-arm64.json":
			http.Error(w, "bad gateway", http.StatusBadGateway)
		case "/" + githubRepository + "/releases/download/v0.1.0-beta.10/update-darwin-arm64.json":
			lowerRequested = true
			_, _ = io.WriteString(w, `{"version":"0.1.0-beta.10","url":"asset","signature":"signed"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	source := newGitHubReleaseSourceFor(server.Client(), server.URL, githubRepository, "darwin-arm64")
	if _, err := source.Manifest(context.Background(), true); err == nil {
		t.Fatal("最高版本清单 502 应返回错误而非静默降级")
	}
	if lowerRequested {
		t.Fatal("最高版本暂不可用时错误降级请求了较低版本")
	}
}

// TestGitHubReleaseSourceRejectsForeignURL 验证清单不能把下载引向其他主机或仓库。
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

// TestAggregateNotesAcrossVersions 验证 V0 直升 V2 时聚合 V2 与 V1 的说明、按从新到旧排列且不包含当前版本。
func TestAggregateNotesAcrossVersions(t *testing.T) {
	notesCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + githubRepository + "/releases":
			_, _ = io.WriteString(w, releasesPageFor(0,
				releaseSectionFor("v0.3.0", true),
				releaseSectionFor("v0.2.0", true),
				releaseSectionFor("v0.1.0", true),
			))
		case "/" + githubRepository + "/releases/download/v0.2.0/update-darwin-arm64.json":
			notesCalls++
			_, _ = io.WriteString(w, `{"version":"0.2.0","notes":"V2 更新内容","url":"a","signature":"s"}`)
		case "/" + githubRepository + "/releases/download/v0.1.0/update-darwin-arm64.json":
			notesCalls++
			_, _ = io.WriteString(w, `{"version":"0.1.0","notes":"V1 更新内容","url":"a","signature":"s"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	source := newGitHubReleaseSourceFor(server.Client(), server.URL, githubRepository, "darwin-arm64")
	got := source.aggregateNotes(context.Background(), "0.1.0-beta.1", "0.2.0", "V2 更新内容", true)
	// 当前是 0.1.0-beta.1 时，高于它的版本含 0.1.0、0.2.0；0.3.0 高于目标 0.2.0 不纳入。
	want := "0.2.0\nV2 更新内容\n\n0.1.0\nV1 更新内容"
	if got != want {
		t.Fatalf("跨版本聚合说明不符:\n得到: %q\n期望: %q", got, want)
	}
	if notesCalls != 1 {
		t.Fatalf("目标说明不应重复请求，实际额外请求中间版本次数=%d", notesCalls)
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
