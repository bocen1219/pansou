package qqpd

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 移动云盘 App 口令（形如 /*99Hgc7ZCKQoW:/）→ 真实分享链接 + 提取码。
// 协议：XML + AES-192-CBC（加密请求体/响应体），公开口令无需登录即可查询。
// 与自用中间层 qqsearch-middle 的 c139_resolve 保持同一套参数。

const (
	klKey       = "2olBaQGYnEKoStYomsd1n7ax" // AES-192
	klKey16     = "PVGDwmcvfs1uV3d1"        // AES-128（列目录）
	klURLInfo   = "https://share-kd-njs.yun.139.com/yun-share/richlifeApp/devapp/IOutLink"
	klURLGen    = "https://share-kd-njs.yun.139.com/yun-share/richlifeApp/devapp/saes_CYOutLink.IOutLink"
	klURLList   = "https://share-kd-njs.yun.139.com/yun-share/richlifeApp/devapp/IOutLink/getOutLinkInfoV6"
	klUA        = "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/150.0.0.0 Mobile Safari/537.36"
	klCacheTTL  = 6 * time.Hour
	klNegTTL    = 30 * time.Minute
	klMaxCodes  = 3 // 每条帖子最多解析几个口令，防止同步搜索被拖慢
	klHTTPLimit = 10 * time.Second
)

var klDeviceInfo = func() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return "1|127.0.0.1|1|13.2.4|Android|Pixel 6|" + hex.EncodeToString(b) + "|02-00-00-00-00-00|android 13|1080X2340|zh||||021|0|"
}()

var (
	klCodeRe       = regexp.MustCompile(`/\*([\w\x{4e00}-\x{9fff}-]{1,64}):/`)
	klResultCodeRe = regexp.MustCompile(`resultCode="([^"]*)"`)
	klEpSeRe       = regexp.MustCompile(`[Ss]\d{1,2}[Ee](\d{1,3})`)
	klEpJiRe       = regexp.MustCompile(`第\s*(\d{1,3})\s*[集期话]`)
	klEpTailRe     = regexp.MustCompile(`(\d{1,3})\s*$`)
)

// klItem 一条口令及其紧邻的标题行
type klItem struct {
	Code     string
	CodeType int
	Title    string
}

// klResolved 口令换出的真实分享
type klResolved struct {
	URL      string
	Password string
	Title    string
	LinkID   string
	Suffix   string // 例如「全12集」
}

type klCacheEntry struct {
	res     klResolved
	ok      bool
	expires time.Time
}

var klCache = struct {
	sync.Mutex
	m map[string]klCacheEntry
}{m: map[string]klCacheEntry{}}

var klVideoExts = map[string]bool{
	"mp4": true, "mkv": true, "iso": true, "ts": true, "avi": true, "mov": true,
	"rmvb": true, "flv": true, "wmv": true, "m2ts": true, "m4v": true, "webm": true,
}

func init() {
	go func() {
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for range t.C {
			now := time.Now()
			klCache.Lock()
			for k, v := range klCache.m {
				if now.After(v.expires) {
					delete(klCache.m, k)
				}
			}
			klCache.Unlock()
		}
	}()
}

// ---------- AES-CBC + base64 ----------

func pkcs7Pad(data []byte, blockSize int) []byte {
	pad := blockSize - len(data)%blockSize
	return append(data, bytes.Repeat([]byte{byte(pad)}, pad)...)
}

func klAESEncrypt(key []byte, plain string) string {
	block, err := aes.NewCipher(key)
	if err != nil {
		return ""
	}
	bs := block.BlockSize()
	data := pkcs7Pad([]byte(plain), bs)
	out := make([]byte, len(data))
	iv := make([]byte, bs)
	if _, err := rand.Read(iv); err != nil {
		return ""
	}
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, data)
	return base64.StdEncoding.EncodeToString(append(iv, out...))
}

func klAESDecrypt(key []byte, b64 string) string {
	clean := strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\n', '\r', '\t':
			return -1
		}
		return r
	}, b64)
	raw, err := base64.StdEncoding.DecodeString(clean)
	if err != nil {
		return ""
	}
	if len(raw) < aes.BlockSize*2 || len(raw)%aes.BlockSize != 0 {
		return ""
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return ""
	}
	iv, ct := raw[:aes.BlockSize], raw[aes.BlockSize:]
	out := make([]byte, len(ct))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, ct)
	pad := int(out[len(out)-1])
	if pad <= 0 || pad > aes.BlockSize || pad > len(out) {
		return ""
	}
	out = out[:len(out)-pad]
	if len(out) >= 2 && out[0] == 0x1f && out[1] == 0x8b {
		zr, err := gzip.NewReader(bytes.NewReader(out))
		if err != nil {
			return ""
		}
		dec, err := io.ReadAll(io.LimitReader(zr, 4<<20))
		_ = zr.Close()
		if err != nil {
			return ""
		}
		out = dec
	}
	return string(out)
}

// ---------- HTTP ----------

func (p *QQPDPlugin) klPost(ctx context.Context, url string, body []byte, headers map[string]string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return ""
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	client := p.httpClient
	if client == nil {
		client = &http.Client{Timeout: klHTTPLimit}
	}
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func (p *QQPDPlugin) klPostXML(ctx context.Context, url, xmlBody string) string {
	enc := klAESEncrypt([]byte(klKey), xmlBody)
	if enc == "" {
		return ""
	}
	headers := map[string]string{
		"Content-Type":       "text/xml; charset=UTF-8",
		"hcy-cool-flag":      "1",
		"type-factory":       "0",
		"Accept-Charset":     "UTF-8",
		"Accept-Language":    "zh-CN",
		"x-DeviceInfo":       klDeviceInfo,
		"x-yun-client-info":  klDeviceInfo,
		"x-yun-app-channel":  "10000023",
		"x-huawei-channelSrc": "10000023",
		"x-MM-Source":        "021",
		"x-SvcType":          "1",
		"x-NetType":          "1",
		"x-yun-user-agent":   "android|Pixel 6|android 13|mCloud13.2.4-021",
		"User-Agent":         klUA,
		"Origin":             "https://yun.139.com",
		"Referer":            "https://yun.139.com/",
	}
	raw := p.klPost(ctx, url, []byte(enc), headers)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "<") {
		return raw
	}
	return klAESDecrypt([]byte(klKey), raw)
}

func klTag(text, name string) string {
	re := regexp.MustCompile("<" + regexp.QuoteMeta(name) + ">([^<]*)</" + regexp.QuoteMeta(name) + ">")
	m := re.FindStringSubmatch(text)
	if len(m) < 2 {
		return ""
	}
	return strings.TrimSpace(html.UnescapeString(m[1]))
}

func klXMLCheck(text string) bool {
	if text == "" {
		return false
	}
	m := klResultCodeRe.FindStringSubmatch(text)
	if len(m) > 1 && m[1] != "" && m[1] != "0" {
		return false
	}
	return true
}

// ---------- 口令解析 ----------

func klCodeType(code string) int {
	for _, r := range code {
		if r < 0x4e00 || r > 0x9fff {
			return 1
		}
	}
	return 2
}

// extractKoulingItems 按出现顺序取出（口令，紧邻的上一行标题）
func extractKoulingItems(text string) []klItem {
	if text == "" {
		return nil
	}
	items := make([]klItem, 0)
	seen := map[string]bool{}
	last := 0
	for _, m := range klCodeRe.FindAllStringSubmatchIndex(text, -1) {
		code := text[m[2]:m[3]]
		seg := text[last:m[0]]
		last = m[1]
		if seen[code] {
			continue
		}
		seen[code] = true
		title := ""
		lines := strings.Split(seg, "\n")
		for i := len(lines) - 1; i >= 0; i-- {
			if s := strings.TrimSpace(lines[i]); s != "" {
				title = s
				break
			}
		}
		title = trimRunes(title, 120)
		items = append(items, klItem{Code: code, CodeType: klCodeType(code), Title: title})
	}
	return items
}

func trimRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func (p *QQPDPlugin) c139Resolve(ctx context.Context, code string, codeType int, password string) (klResolved, bool) {
	pwd := password
	isPwd := 0
	if pwd != "" {
		isPwd = 1
	}
	infoXML := fmt.Sprintf(
		`<getOutLinkInfoV6><getOutLinkInfoReq><account></account><bNum>1</bNum>`+
			`<caSrt>0</caSrt><coSrt>0</coSrt><eNum>100</eNum><isPasswd>%d</isPasswd>`+
			`<passwd><![CDATA[%s]]></passwd><linkCode><![CDATA[%s]]></linkCode>`+
			`<linkCodeType>%d</linkCodeType><pCaID><![CDATA[root]]></pCaID><srtDr>1</srtDr>`+
			`</getOutLinkInfoReq></getOutLinkInfoV6>`, isPwd, pwd, code, codeType)
	info := p.klPostXML(ctx, klURLInfo, infoXML)
	if !klXMLCheck(info) {
		return klResolved{}, false
	}
	if pwd == "" {
		pwd = klTag(info, "password")
	}
	title := klTag(info, "lkName")
	genXML := fmt.Sprintf(
		`<getOutLinkGeneralV4><getOutLinkGeneralReq><account></account><linkID></linkID>`+
			`<passwd><![CDATA[%s]]></passwd><pCaID><![CDATA[root]]></pCaID><caSrt>0</caSrt>`+
			`<coSrt>0</coSrt><srtDr>1</srtDr><bNum>1</bNum><eNum>100</eNum><isLinkCode>0</isLinkCode>`+
			`<linkCode><![CDATA[%s]]></linkCode><linkCodeType>%d</linkCodeType>`+
			`</getOutLinkGeneralReq></getOutLinkGeneralV4>`, pwd, code, codeType)
	gen := p.klPostXML(ctx, klURLGen, genXML)
	if !klXMLCheck(gen) {
		return klResolved{}, false
	}
	u := klTag(gen, "url")
	if !strings.HasPrefix(u, "http") {
		return klResolved{}, false
	}
	res := klResolved{URL: u, Password: pwd, Title: title, LinkID: klTag(gen, "linkID")}
	if t := klTag(gen, "lkName"); t != "" {
		res.Title = t
	}
	return res, true
}

// klListDir 列分享目录（AES-128 包裹的 JSON），用于统计「全N集」后缀
func (p *QQPDPlugin) klListDir(ctx context.Context, linkID, pca, pwd string) map[string]interface{} {
	reqObj := map[string]interface{}{
		"getOutLinkInfoReq": map[string]interface{}{
			"account": "", "linkID": linkID, "passwd": pwd, "caSrt": 1, "coSrt": 1,
			"srtDr": 0, "bNum": 1, "pCaID": pca, "eNum": 200,
		},
	}
	plain, err := json.Marshal(reqObj)
	if err != nil {
		return nil
	}
	enc := klAESEncrypt([]byte(klKey16), string(plain))
	if enc == "" {
		return nil
	}
	headers := map[string]string{
		"hcy-cool-flag":       "1",
		"x-deviceinfo":        "||3|12.27.0|||||chrome 150.0.0.0|360X444|zh-cn|||",
		"x-huawei-channelsrc": "10245500",
		"x-mm-source":         "0002",
		"Content-Type":        "application/json;charset=UTF-8",
		"User-Agent":          klUA,
		"Origin":              "https://yun.139.com",
		"Referer":             "https://yun.139.com/",
		"Accept":              "application/json, text/plain, */*",
	}
	raw := p.klPost(ctx, klURLList, []byte(enc), headers)
	if raw == "" {
		return nil
	}
	body := raw
	if !strings.HasPrefix(raw, "{") {
		body = klAESDecrypt([]byte(klKey16), raw)
		if body == "" {
			return nil
		}
	}
	var out map[string]interface{}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		return nil
	}
	return out
}

// klEpisodeSuffix 统计分享里视频文件编号，连续 1..N 时返回「全N集」，否则「共N集」
func (p *QQPDPlugin) klEpisodeSuffix(ctx context.Context, linkID, pwd string) string {
	if linkID == "" {
		return ""
	}
	names := make([]string, 0, 32)
	var walk func(pca string, depth int)
	walk = func(pca string, depth int) {
		if len(names) > 500 {
			return
		}
		j := p.klListDir(ctx, linkID, pca, pwd)
		if j == nil {
			return
		}
		data, _ := j["data"].(map[string]interface{})
		if data == nil {
			return
		}
		if cas, ok := data["caLst"].([]interface{}); ok {
			for _, it := range cas {
				m, _ := it.(map[string]interface{})
				if m == nil {
					continue
				}
				if depth < 2 {
					walk(klIDString(m["caID"]), depth+1)
				}
			}
		}
		if cos, ok := data["coLst"].([]interface{}); ok {
			for _, it := range cos {
				m, _ := it.(map[string]interface{})
				if m == nil {
					continue
				}
				if t, ok := klFloat(m["coType"]); ok && int(t) == 2 {
					if depth < 2 {
						walk(klIDString(m["coID"]), depth+1)
					}
					continue
				}
				cn, _ := m["coName"].(string)
				name := strings.TrimSpace(cn)
				ext := ""
				if i := strings.LastIndex(name, "."); i >= 0 {
					ext = strings.ToLower(strings.TrimSpace(name[i+1:]))
				}
				if klVideoExts[ext] {
					names = append(names, name)
				}
			}
		}
	}
	walk("root", 0)
	if len(names) < 2 {
		return ""
	}
	nums := make([]int, 0, len(names))
	for _, name := range names {
		base := name
		if i := strings.LastIndex(base, "."); i >= 0 {
			base = base[:i]
		}
		var m []string
		for _, re := range []*regexp.Regexp{klEpSeRe, klEpJiRe, klEpTailRe} {
			if mm := re.FindStringSubmatch(base); len(mm) > 1 {
				m = mm
				break
			}
		}
		if m == nil {
			nums = nil
			break
		}
		n, err := strconv.Atoi(m[1])
		if err != nil {
			nums = nil
			break
		}
		nums = append(nums, n)
	}
	if len(nums) == 0 {
		return ""
	}
	sorted := append([]int(nil), nums...)
	sort.Ints(sorted)
	cont := len(sorted) == len(names)
	for i, n := range sorted {
		if n != i+1 {
			cont = false
			break
		}
	}
	if cont {
		return fmt.Sprintf("全%d集", len(names))
	}
	return fmt.Sprintf("共%d集", len(names))
}

// resolveKouling 带缓存的：口令 → 分享（含 全N集 后缀）
func (p *QQPDPlugin) resolveKouling(ctx context.Context, code string, codeType int, password string) (klResolved, bool) {
	key := code + "|" + password
	now := time.Now()
	klCache.Lock()
	if e, ok := klCache.m[key]; ok && now.Before(e.expires) {
		klCache.Unlock()
		return e.res, e.ok
	}
	klCache.Unlock()

	res, ok := p.c139Resolve(ctx, code, codeType, password)
	if ok {
		res.Suffix = p.klEpisodeSuffix(ctx, res.LinkID, res.Password)
	}
	entry := klCacheEntry{res: res, ok: ok, expires: now.Add(klCacheTTL)}
	if !ok {
		entry.expires = now.Add(klNegTTL)
	}
	klCache.Lock()
	klCache.m[key] = entry
	klCache.Unlock()
	return res, ok
}

// klMatchNorm 归一化标题用于关键词匹配
var klNormRe = regexp.MustCompile(`[\s\-_（）()\[\]【】:：,，.。]+`)

func klMatchNorm(s string) string {
	return strings.ToLower(klNormRe.ReplaceAllString(s, ""))
}

// klIDString JSON 数字（float64）或字符串 → 字符串 ID，避免科学计数法
func klIDString(v interface{}) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case json.Number:
		return t.String()
	case nil:
		return ""
	default:
		return fmt.Sprintf("%v", t)
	}
}

func klFloat(v interface{}) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case json.Number:
		f, err := t.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(t, 64)
		return f, err == nil
	}
	return 0, false
}

var klEpMarkRe = regexp.MustCompile(`(全\s*\d*\s*集|全集|完结|更新?至?\s*\d+\s*集|共\s*\d+\s*集)`)

// klHasEpisodeMark 标题里是否已经带有「全N集 / 共N集 / 完结」这类标记
func klHasEpisodeMark(s string) bool { return klEpMarkRe.MatchString(s) }
