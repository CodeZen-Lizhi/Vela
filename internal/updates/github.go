package updates

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/netproxy"
	"golang.org/x/net/html"
)

const (
	// githubOrigin、githubRepository 与 releaseTagPrefix 固定官方匿名更新源，避免客户端接受任意下载地址。
	githubOrigin      = "https://github.com"
	githubRepository  = "CodeZen-Lizhi/Vela"
	releaseTagPrefix  = "v"
	maxReleasePageLen = 4 << 20
	// maxReleasePages 限制单次检查读取的公开 Releases 分页数，避免异常分页导致无限翻页。
	maxReleasePages = 20
	// candidateCacheTTL 复用同一次检查中的候选列表，避免刚选完目标又重复抓取 Release 页面。
	candidateCacheTTL = 15 * time.Second
	// notesCacheTTL 缓存中间版本发行说明；目标版本每次仍读取最新清单。
	notesCacheTTL = time.Hour
	// notesConcurrency 限制并行读取中间版本清单的数量，兼顾速度与本机/代理连接压力。
	notesConcurrency = 4
)

// releaseCandidate 表示公开 Releases 页面中一个非草稿发布及其解析后的版本。
type releaseCandidate struct {
	// tag 是 Git 标签，version 是解析后的语义版本。
	tag     string
	version semanticVersion
	// githubPrerelease 是 GitHub Release 页面标记的 Pre-release，区别于标签中的预发布后缀。
	githubPrerelease bool
}

// cachedNotes 保存一个已发布版本说明及其缓存时间。
type cachedNotes struct {
	notes    string
	cachedAt time.Time
}

// manifestFile 只读取平台更新清单中的版本号与发行说明。
type manifestFile struct {
	Version string `json:"version"`
	Notes   string `json:"notes"`
}

// githubReleaseSource 通过公开 Releases 分页发现全部候选版本，按语义版本号选择最高版本并读取其签名更新清单。
type githubReleaseSource struct {
	// client 复用系统代理读取公开更新资源。
	client *http.Client
	// origin 是固定 GitHub 域名，测试时可为回环地址。
	origin string
	// repository 是唯一允许的更新仓库。
	repository string
	// platform 是 MyGo 更新清单的平台后缀。
	platform string
	// mu 保护候选与中间版本说明缓存；缓存仅减少重复请求，不影响版本号比较规则。
	mu             sync.Mutex
	candidatesAt   time.Time
	candidatesList []releaseCandidate
	notesCache     map[string]cachedNotes
}

// newGitHubReleaseSource 使用与 MyGo 相同的系统代理读取固定仓库的公开 Releases。
func newGitHubReleaseSource() *githubReleaseSource {
	return newGitHubReleaseSourceFor(
		&http.Client{Transport: netproxy.Transport()},
		githubOrigin,
		githubRepository,
		runtime.GOOS+"-"+runtime.GOARCH,
	)
}

// newGitHubReleaseSourceFor 允许测试替换同形 HTTPS 或回环地址，不改变生产更新身份。
func newGitHubReleaseSourceFor(client *http.Client, origin, repository, platform string) *githubReleaseSource {
	return &githubReleaseSource{
		client:     client,
		origin:     strings.TrimRight(origin, "/"),
		repository: repository,
		platform:   platform,
		notesCache: make(map[string]cachedNotes),
	}
}

// Manifest 读取公开 Releases 分页，选择当前渠道内版本号最高的可见发布并返回其平台更新清单。
// 目标平台清单网络异常直接返回错误，不回退到较低版本；仅对明确不存在的 404 资产跳过该版本。
func (s *githubReleaseSource) Manifest(ctx context.Context, prereleases bool) (io.ReadCloser, error) {
	candidates, err := s.releaseCandidates(ctx, prereleases)
	if err != nil {
		return nil, err
	}
	for _, candidate := range candidates {
		manifestURL, err := s.releaseURL(candidate.tag, "update-"+s.platform+".json")
		if err != nil {
			return nil, err
		}
		body, status, err := s.getWithStatus(ctx, manifestURL)
		if err != nil {
			return nil, err
		}
		if status == http.StatusNotFound {
			// 该平台没有对应构建（如历史单平台版本）时跳过；其余失败绝不降级到旧版本。
			body.Close()
			continue
		}
		return body, nil
	}
	// MyGo 以非正版本比较作为“没有更新”，占位清单不会进入下载或安装。
	body := `{"version":"0.0.0","url":"` + s.origin + `/no-release","signature":"none"}`
	return io.NopCloser(strings.NewReader(body)), nil
}

// Open 只接受本仓库 Release 下载地址；下载内容仍由 MyGo 校验公钥签名。
func (s *githubReleaseSource) Open(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	if err := s.validateReleaseURL(rawURL); err != nil {
		return nil, err
	}
	return s.get(ctx, rawURL)
}

// aggregateNotes 汇总当前版本之后至目标版本（含）的全部发行说明，按版本从新到旧排列。
// 中间版本说明读取失败只跳过该段，不阻断目标版本更新；无跨版本或聚合结果为空时原样返回目标说明。
func (s *githubReleaseSource) aggregateNotes(ctx context.Context, current, target, targetNotes string, prereleases bool) string {
	currentVersion, okCurrent := parseSemanticVersion(releaseTagPrefix + strings.TrimPrefix(current, releaseTagPrefix))
	targetVersion, okTarget := parseSemanticVersion(releaseTagPrefix + strings.TrimPrefix(target, releaseTagPrefix))
	if !okCurrent || !okTarget {
		return targetNotes
	}
	candidates, err := s.releaseCandidates(ctx, prereleases)
	if err != nil {
		return targetNotes
	}
	var between []releaseCandidate
	hasTarget := false
	for _, candidate := range candidates {
		if compareSemanticVersion(candidate.version, currentVersion) <= 0 || compareSemanticVersion(candidate.version, targetVersion) > 0 {
			continue
		}
		between = append(between, candidate)
		if compareSemanticVersion(candidate.version, targetVersion) == 0 {
			hasTarget = true
		}
	}
	if len(between) == 0 {
		return targetNotes
	}

	notesByTag := make(map[string]string, len(between))
	pending := make([]releaseCandidate, 0, len(between))
	// 目标版本说明直接采用本次检查读到的目标清单，避免目标标签非标准时错配或重复拉取。
	for _, candidate := range between {
		if hasTarget && compareSemanticVersion(candidate.version, targetVersion) == 0 {
			notesByTag[candidate.tag] = targetNotes
		} else {
			pending = append(pending, candidate)
		}
	}

	jobs := make(chan releaseCandidate)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < notesConcurrency; i++ {
		wg.Go(func() {
			for candidate := range jobs {
				if notes, ok := s.fetchVersionNotes(ctx, candidate.tag); ok {
					mu.Lock()
					notesByTag[candidate.tag] = notes
					mu.Unlock()
				}
			}
		})
	}
loop:
	for _, candidate := range pending {
		select {
		case jobs <- candidate:
		case <-ctx.Done():
			break loop
		}
	}
	close(jobs)
	wg.Wait()

	sections := make([]string, 0, len(between))
	for _, candidate := range between {
		notes := strings.TrimSpace(notesByTag[candidate.tag])
		if notes != "" {
			sections = append(sections, strings.TrimPrefix(candidate.tag, releaseTagPrefix)+"\n"+notes)
		}
	}
	if len(sections) == 0 {
		if strings.TrimSpace(targetNotes) == "" {
			return targetNotes
		}
		return strings.TrimPrefix(target, releaseTagPrefix) + "\n" + strings.TrimSpace(targetNotes)
	}
	return strings.Join(sections, "\n\n")
}

// fetchVersionNotes 读取指定标签平台清单中的发行说明，带进程内短时缓存。
func (s *githubReleaseSource) fetchVersionNotes(ctx context.Context, tag string) (string, bool) {
	s.mu.Lock()
	if item, ok := s.notesCache[tag]; ok && time.Since(item.cachedAt) < notesCacheTTL {
		s.mu.Unlock()
		return item.notes, true
	}
	s.mu.Unlock()

	manifestURL, err := s.releaseURL(tag, "update-"+s.platform+".json")
	if err != nil {
		return "", false
	}
	body, status, err := s.getWithStatus(ctx, manifestURL)
	if err != nil || status != http.StatusOK {
		if body != nil {
			body.Close()
		}
		return "", false
	}
	defer body.Close()
	var manifest manifestFile
	if err := json.NewDecoder(io.LimitReader(body, maxReleasePageLen)).Decode(&manifest); err != nil {
		return "", false
	}
	notes := manifest.Notes
	s.mu.Lock()
	s.notesCache[tag] = cachedNotes{notes: notes, cachedAt: time.Now()}
	s.mu.Unlock()
	return notes, true
}

// releaseCandidates 返回符合当前渠道的全部候选版本，按语义版本号降序排列（不依赖页面展示顺序）。
func (s *githubReleaseSource) releaseCandidates(ctx context.Context, prereleases bool) ([]releaseCandidate, error) {
	s.mu.Lock()
	cached := s.candidatesList
	fresh := time.Since(s.candidatesAt) < candidateCacheTTL
	s.mu.Unlock()
	if fresh && cached != nil {
		return filterCandidates(cached, prereleases), nil
	}

	var all []releaseCandidate
	seen := make(map[string]bool)
	for page := 1; page <= maxReleasePages; page++ {
		pageURL := s.origin + "/" + s.repository + "/releases"
		if page > 1 {
			pageURL += "?page=" + strconv.Itoa(page)
		}
		body, err := s.get(ctx, pageURL)
		if err != nil {
			return nil, fmt.Errorf("读取 GitHub Releases 页面: %w", err)
		}
		content, err := io.ReadAll(io.LimitReader(body, maxReleasePageLen))
		body.Close()
		if err != nil {
			return nil, fmt.Errorf("读取 GitHub Releases 页面: %w", err)
		}
		parsed, hasNext, validPage := s.parseReleasePage(content)
		if !validPage {
			return nil, errors.New("解析 GitHub Releases 页面失败：未识别的页面内容")
		}
		added := 0
		for _, candidate := range parsed {
			if !seen[candidate.tag] {
				seen[candidate.tag] = true
				all = append(all, candidate)
				added++
			}
		}
		if !hasNext || added == 0 {
			break
		}
		if page == maxReleasePages {
			log.Printf("应用更新候选版本分页达到上限 %d 页，仅比较已读取候选", maxReleasePages)
		}
	}
	sort.Slice(all, func(i, j int) bool {
		return compareSemanticVersion(all[i].version, all[j].version) > 0
	})
	s.mu.Lock()
	s.candidatesAt = time.Now()
	s.candidatesList = all
	s.mu.Unlock()
	return filterCandidates(all, prereleases), nil
}

// filterCandidates 按渠道过滤预发布版本，保持已排好的版本号降序。
func filterCandidates(all []releaseCandidate, prereleases bool) []releaseCandidate {
	result := make([]releaseCandidate, 0, len(all))
	for _, candidate := range all {
		if !prereleases && (candidate.githubPrerelease || candidate.version.prerelease != "") {
			continue
		}
		result = append(result, candidate)
	}
	return result
}

// parseReleasePage 解析公开 Releases HTML，提取各发布卡片（data-release-anchor）的标签和 Pre-release 标记。
// validPage 表示这是有效的 Releases 页面（允许无发布的空列表），避免把登录页/验证页误判为“已是最新版本”。
func (s *githubReleaseSource) parseReleasePage(content []byte) (candidates []releaseCandidate, hasNext bool, validPage bool) {
	tokenizer := html.NewTokenizer(bytes.NewReader(content))
	sectionDepth := 0
	releaseDepth := 0
	sectionTag := ""
	var sectionText strings.Builder
	var titleText strings.Builder
	inTitle := false
	var looseTags []string
	seenLoose := make(map[string]bool)
	hasReleaseLabel := false

	flushSection := func() {
		prerelease := strings.Contains(sectionText.String(), "Pre-release")
		if tag, ok := s.tagFromReleaseURL(s.origin + "/" + s.repository + "/releases/tag/" + sectionTag); ok {
			if version, ok := parseSemanticVersion(tag); ok {
				candidates = append(candidates, releaseCandidate{tag: tag, version: version, githubPrerelease: prerelease})
			}
		}
		sectionTag = ""
		sectionText.Reset()
	}

	for {
		tt := tokenizer.Next()
		switch tt {
		case html.ErrorToken:
			if releaseDepth > 0 && sectionTag != "" {
				flushSection()
			}
			// 非标准卡片结构兜底：仅在未识别到任何卡片时，把页面中的合法 Release 链接纳入。
			if len(candidates) == 0 {
				for _, tag := range looseTags {
					if version, ok := parseSemanticVersion(tag); ok {
						candidates = append(candidates, releaseCandidate{tag: tag, version: version, githubPrerelease: version.prerelease != ""})
					}
				}
			}
			lowerTitle := strings.ToLower(titleText.String())
			validPage = strings.Contains(lowerTitle, "releases") || hasReleaseLabel
			return candidates, hasNext, validPage

		case html.StartTagToken, html.SelfClosingTagToken:
			token := tokenizer.Token()
			switch token.Data {
			case "title":
				inTitle = true
			case "section":
				sectionDepth++
				anchor := ""
				for _, attr := range token.Attr {
					if attr.Key == "data-release-anchor" && strings.HasPrefix(attr.Val, "release-") {
						anchor = strings.TrimPrefix(attr.Val, "release-")
						break
					}
				}
				if anchor != "" && releaseDepth == 0 {
					releaseDepth = sectionDepth
					sectionTag = anchor
					sectionText.Reset()
				}
			case "a":
				href := ""
				rel := ""
				for _, attr := range token.Attr {
					switch attr.Key {
					case "href":
						href = attr.Val
					case "rel":
						rel = attr.Val
					}
				}
				if strings.Contains(rel, "next") {
					hasNext = true
				}
				if tag, ok := s.tagFromReleaseURL(s.absoluteReleaseURL(href)); ok {
					hasReleaseLabel = true
					if releaseDepth == 0 && !seenLoose[tag] {
						seenLoose[tag] = true
						looseTags = append(looseTags, tag)
					}
				}
			}

		case html.TextToken:
			text := tokenizer.Token().Data
			if inTitle {
				titleText.WriteString(text)
			}
			if releaseDepth > 0 {
				sectionText.WriteString(text)
				sectionText.WriteByte(' ')
			}

		case html.EndTagToken:
			switch tokenizer.Token().Data {
			case "title":
				inTitle = false
			case "section":
				if releaseDepth > 0 && sectionDepth == releaseDepth {
					flushSection()
					releaseDepth = 0
				}
				if sectionDepth > 0 {
					sectionDepth--
				}
			}
		}
	}
}

// absoluteReleaseURL 将相对 Release 链接补全为绝对地址，便于复用同一归属校验。
func (s *githubReleaseSource) absoluteReleaseURL(href string) string {
	if strings.HasPrefix(href, "/") {
		return s.origin + href
	}
	return href
}

// tagFromReleaseURL 拒绝指向其他仓库或路径的条目，避免公开页面将更新导向别处。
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
	body, _, err := s.getWithStatus(ctx, rawURL)
	if err != nil {
		return nil, err
	}
	return body, nil
}

// getWithStatus 读取 HTTPS（或回环测试）资源并返回响应体与 HTTP 状态码。
// 200 与 404 返回给调用方区分处理，其余状态码关闭响应体并返回带真实状态码的错误。
func (s *githubReleaseSource) getWithStatus(ctx context.Context, rawURL string) (io.ReadCloser, int, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1" || u.Hostname() == "localhost")) {
		return nil, 0, fmt.Errorf("拒绝读取非 HTTPS 更新地址 %s", rawURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "vela-updater")
	if strings.HasSuffix(u.Path, "/releases") {
		// 定时复查需要及时感知新公开版本，要求中间缓存重新验证。
		req.Header.Set("Cache-Control", "no-cache")
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound {
		status := resp.Status
		resp.Body.Close()
		return nil, resp.StatusCode, fmt.Errorf("GET %s: %s", rawURL, status)
	}
	return resp.Body, resp.StatusCode, nil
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
