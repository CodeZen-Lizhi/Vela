package updates

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/netproxy"
)

const (
	// githubOrigin、githubRepository 与 releaseTagPrefix 固定官方匿名更新源，避免客户端接受任意下载地址。
	githubOrigin      = "https://github.com"
	githubRepository  = "CodeZen-Lizhi/Vela"
	releaseTagPrefix  = "v"
	maxReleaseFeedLen = 4 << 20
)

// atomFeed 只解析 GitHub Releases 公开 Atom 源中定位版本所需的字段。
type atomFeed struct {
	// Entries 是公开动态按发布时间列出的 Release。
	Entries []atomEntry `xml:"entry"`
}

// atomEntry 保存一个版本的公开链接，不包含需要认证或 API 配额的发布数据。
type atomEntry struct {
	// Links 包含指向 Release 页面和动态自身的链接。
	Links []atomLink `xml:"link"`
}

// atomLink 描述 Atom 条目中的版本页面地址。
type atomLink struct {
	// Relation 是 Atom 链接关系，空值与 alternate 都指向发布页面。
	Relation string `xml:"rel,attr"`
	// Href 是链接的绝对地址。
	Href string `xml:"href,attr"`
}

// githubReleaseSource 通过公开 Atom 源发现版本，再读取官方 Release 中的签名更新清单。
type githubReleaseSource struct {
	// client 复用系统代理读取公开更新资源。
	client *http.Client
	// origin 是固定 GitHub 域名，测试时可为回环地址。
	origin string
	// repository 是唯一允许的更新仓库。
	repository string
	// platform 是 MyGo 更新清单的平台后缀。
	platform string
}

// newGitHubReleaseSource 使用与 MyGo 相同的系统代理读取固定仓库的公开 Releases。
func newGitHubReleaseSource() mygo.UpdateSource {
	return newGitHubReleaseSourceFor(
		&http.Client{Transport: netproxy.Transport()},
		githubOrigin,
		githubRepository,
		runtime.GOOS+"-"+runtime.GOARCH,
	)
}

// newGitHubReleaseSourceFor 允许测试替换同形 HTTPS 或回环地址，不改变生产更新身份。
func newGitHubReleaseSourceFor(client *http.Client, origin, repository, platform string) *githubReleaseSource {
	return &githubReleaseSource{client: client, origin: strings.TrimRight(origin, "/"), repository: repository, platform: platform}
}

// Manifest 读取 Releases Atom 源，选择版本最高的可见发布后返回其平台更新清单。
func (s *githubReleaseSource) Manifest(ctx context.Context, prereleases bool) (io.ReadCloser, error) {
	tags, err := s.releaseTags(ctx)
	if err != nil {
		return nil, err
	}
	var selectedTag string
	var selected semanticVersion
	for _, tag := range tags {
		version, ok := parseSemanticVersion(tag)
		if !ok || !prereleases && version.prerelease != "" {
			continue
		}
		if selectedTag == "" || compareSemanticVersion(version, selected) > 0 {
			selectedTag, selected = tag, version
		}
	}
	if selectedTag == "" {
		// MyGo 以非正版本比较作为“没有更新”，占位清单不会进入下载或安装。
		body := `{"version":"0.0.0","url":"` + s.origin + `/no-release","signature":"none"}`
		return io.NopCloser(strings.NewReader(body)), nil
	}
	manifestURL, err := s.releaseURL(selectedTag, "update-"+s.platform+".json")
	if err != nil {
		return nil, err
	}
	return s.get(ctx, manifestURL)
}

// Open 只接受本仓库 Release 下载地址；下载内容仍由 MyGo 校验公钥签名。
func (s *githubReleaseSource) Open(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	if err := s.validateReleaseURL(rawURL); err != nil {
		return nil, err
	}
	return s.get(ctx, rawURL)
}

// releaseTags 从公开 Atom 源收集 Release 标签；该地址不依赖 GitHub REST API。
func (s *githubReleaseSource) releaseTags(ctx context.Context) ([]string, error) {
	feedURL := s.origin + "/" + s.repository + "/releases.atom"
	body, err := s.get(ctx, feedURL)
	if err != nil {
		return nil, fmt.Errorf("读取 GitHub Releases 动态: %w", err)
	}
	defer body.Close()
	var feed atomFeed
	if err := xml.NewDecoder(io.LimitReader(body, maxReleaseFeedLen)).Decode(&feed); err != nil {
		return nil, fmt.Errorf("解析 GitHub Releases 动态: %w", err)
	}
	var tags []string
	for _, entry := range feed.Entries {
		for _, link := range entry.Links {
			if link.Relation != "" && link.Relation != "alternate" {
				continue
			}
			tag, ok := s.tagFromReleaseURL(link.Href)
			if ok {
				tags = append(tags, tag)
				break
			}
		}
	}
	return tags, nil
}

// tagFromReleaseURL 拒绝指向其他仓库或路径的条目，避免公开动态将更新导向别处。
func (s *githubReleaseSource) tagFromReleaseURL(rawURL string) (string, bool) {
	u, err := url.Parse(rawURL)
	if err != nil || !s.sameOrigin(u) || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	prefix := "/" + s.repository + "/releases/tag/"
	if !strings.HasPrefix(u.Path, prefix) {
		return "", false
	}
	tag := strings.TrimPrefix(u.Path, prefix)
	if tag == "" || strings.Contains(tag, "/") || strings.Contains(tag, "..") {
		return "", false
	}
	return tag, true
}

// releaseURL 组装固定仓库和版本的更新资产地址。
func (s *githubReleaseSource) releaseURL(tag, name string) (string, error) {
	if strings.Contains(tag, "/") || strings.Contains(tag, "..") || strings.Contains(name, "/") || strings.Contains(name, "..") {
		return "", errors.New("无效的发布资产路径")
	}
	return s.origin + "/" + s.repository + "/releases/download/" + tag + "/" + name, nil
}

// validateReleaseURL 限制资产下载到固定仓库的 Release 路径并保留 TLS 身份。
func (s *githubReleaseSource) validateReleaseURL(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil || !s.sameOrigin(u) || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("更新资产地址不是固定的官方 GitHub Releases 来源")
	}
	prefix := "/" + s.repository + "/releases/download/"
	if !strings.HasPrefix(u.Path, prefix) || strings.Contains(u.Path, "..") {
		return errors.New("更新资产地址不属于 Vela 官方发布")
	}
	return nil
}

// sameOrigin 核对协议、主机与端口，防止相似域名或降级协议绕过来源限制。
func (s *githubReleaseSource) sameOrigin(u *url.URL) bool {
	origin, err := url.Parse(s.origin)
	if err != nil || u.Scheme != origin.Scheme || u.Host != origin.Host || u.User != nil {
		return false
	}
	return true
}

// get 使用系统代理读取公开 HTTPS 资源，仅将 200 响应当作有效更新内容。
func (s *githubReleaseSource) get(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1" || u.Hostname() == "localhost")) {
		return nil, fmt.Errorf("拒绝读取非 HTTPS 更新地址 %s", rawURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "vela-updater")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("GET %s: %s", rawURL, resp.Status)
	}
	return resp.Body, nil
}

// semanticVersion 仅保留版本比较需要的核心数字与预发布标识。
type semanticVersion struct {
	// core 是去掉前导零的主版本、次版本与修订版本。
	core [3]string
	// prerelease 保留连字符后的原始预发布标识，空值表示正式版。
	prerelease string
}

// parseSemanticVersion 解析本项目固定的 v主版本.次版本.修订版本[-预发布] 标签。
func parseSemanticVersion(tag string) (semanticVersion, bool) {
	if !strings.HasPrefix(tag, releaseTagPrefix) {
		return semanticVersion{}, false
	}
	raw := strings.TrimPrefix(tag, releaseTagPrefix)
	if i := strings.IndexByte(raw, '+'); i >= 0 {
		raw = raw[:i]
	}
	coreText, prerelease, _ := strings.Cut(raw, "-")
	parts := strings.Split(coreText, ".")
	if len(parts) != 3 {
		return semanticVersion{}, false
	}
	var version semanticVersion
	for i, part := range parts {
		if !decimal(part) {
			return semanticVersion{}, false
		}
		version.core[i] = strings.TrimLeft(part, "0")
		if version.core[i] == "" {
			version.core[i] = "0"
		}
	}
	if prerelease != "" {
		for _, identifier := range strings.Split(prerelease, ".") {
			if identifier == "" || !semanticIdentifier(identifier) {
				return semanticVersion{}, false
			}
		}
	}
	version.prerelease = prerelease
	return version, true
}

// decimal 判断非空标识是否仅由 ASCII 数字组成。
func decimal(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// semanticIdentifier 判断预发布标识是否符合字母数字和连字符组成的 SemVer 约束。
func semanticIdentifier(value string) bool {
	for _, r := range value {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '-') {
			return false
		}
	}
	return true
}

// compareSemanticVersion 按 SemVer 规则比较版本，正式版高于同核心版本的测试版。
func compareSemanticVersion(a, b semanticVersion) int {
	for i := range a.core {
		if compared := compareDecimal(a.core[i], b.core[i]); compared != 0 {
			return compared
		}
	}
	if a.prerelease == b.prerelease {
		return 0
	}
	if a.prerelease == "" {
		return 1
	}
	if b.prerelease == "" {
		return -1
	}
	left, right := strings.Split(a.prerelease, "."), strings.Split(b.prerelease, ".")
	for i := 0; i < len(left) && i < len(right); i++ {
		if left[i] == right[i] {
			continue
		}
		leftNumeric, rightNumeric := decimal(left[i]), decimal(right[i])
		switch {
		case leftNumeric && rightNumeric:
			return compareDecimal(left[i], right[i])
		case leftNumeric:
			return -1
		case rightNumeric:
			return 1
		case left[i] < right[i]:
			return -1
		default:
			return 1
		}
	}
	switch {
	case len(left) < len(right):
		return -1
	case len(left) > len(right):
		return 1
	default:
		return 0
	}
}

// compareDecimal 比较去掉前导零后长度无界的十进制数字字符串。
func compareDecimal(left, right string) int {
	left, right = strings.TrimLeft(left, "0"), strings.TrimLeft(right, "0")
	if len(left) != len(right) {
		if len(left) < len(right) {
			return -1
		}
		return 1
	}
	return strings.Compare(left, right)
}
