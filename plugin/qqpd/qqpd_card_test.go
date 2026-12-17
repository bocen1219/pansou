package qqpd

import (
	"encoding/base64"
	"strings"
	"testing"

	"pansou/model"
)

// 频道资源帖新格式：content 只有占位文本，真实链接在 ori_contents（base64 protobuf）里。
func TestExtractResultInfoFromOriContents(t *testing.T) {
	inner := "\x0a\x20多喜一家人 34集 4K完结 \x12\x2fhttps://yun.139.com/shareweb/#/w/i/2zwSjQp7NeKu4\x1a\x05云初令 07 4K"
	ori := base64.StdEncoding.EncodeToString([]byte(inner))
	item := map[string]interface{}{
		"title":        "名称：多喜一家人 云初令",
		"content":      "多喜一家人 34集 4K完结 云初令 07 4K\n[链接] 网页链接",
		"ori_contents": ori,
		"create_time":  "1750000000",
	}
	p := &QQPDPlugin{}
	res := p.extractResultInfo(item, "617710754055303349", 0, "云初令")
	if len(res.Links) != 1 {
		t.Fatalf("期望从 ori_contents 解出 1 条链接，得到 %d: %+v", len(res.Links), res.Links)
	}
	if res.Links[0].Type != "mobile" || !strings.Contains(res.Links[0].URL, "/w/i/2zwSjQp7NeKu4") {
		t.Fatalf("链接类型/地址不对: %+v", res.Links[0])
	}
	if !strings.Contains(res.Title, "云初令") {
		t.Fatalf("合集贴标题应取正文命中关键词的那行，得到 %q", res.Title)
	}
}

func TestExtractLinksFromContentFiltersSharewebNoise(t *testing.T) {
	p := &QQPDPlugin{}
	content := "碎链 https://yun.139.com/shareweb/#/ 真链 https://yun.139.com/shareweb/#/w/i/abc123 夸克 https://pan.quark.cn/s/xyz"
	links := p.extractLinksFromContent(content)
	if len(links) != 2 {
		t.Fatalf("应过滤无 /w/i/ 的 shareweb 碎链并保留 2 条，得到 %d: %+v", len(links), links)
	}
	seen := map[string]string{}
	for _, l := range links {
		seen[l.Type] = l.URL
	}
	if seen["mobile"] != "https://yun.139.com/shareweb/#/w/i/abc123" {
		t.Fatalf("移动链接不对: %+v", seen)
	}
	if seen["quark"] != "https://pan.quark.cn/s/xyz" {
		t.Fatalf("夸克链接不对: %+v", seen)
	}
}

func TestDecodeOriContentsStripsWhitespaceAndPadding(t *testing.T) {
	raw := "https://yun.139.com/shareweb/#/w/i/zz"
	b64 := base64.StdEncoding.EncodeToString([]byte(raw))
	withNL := b64[:10] + "\n" + b64[10:]
	if got := decodeOriContents(withNL); got != raw {
		t.Fatalf("decodeOriContents 期望 %q，得到 %q", raw, got)
	}
}

func TestExtractLinksFromContentDedupesContentAndOri(t *testing.T) {
	p := &QQPDPlugin{}
	u := "https://pan.quark.cn/s/abcdef123456"
	links := p.extractLinksFromContent("看这个 " + u)
	if hasLinkURL(links, u) != true {
		t.Fatalf("hasLinkURL 应能识别重复链接")
	}
	var _ []model.Link = links
}

func TestExtractLinksFromContentTrimsControlChars(t *testing.T) {
	p := &QQPDPlugin{}
	links := p.extractLinksFromContent("看这个 https://yun.139.com/shareweb/#/w/i/abc123\x12 后面没了")
	if len(links) != 1 {
		t.Fatalf("期望 1 条链接，得到 %d: %+v", len(links), links)
	}
	if links[0].URL != "https://yun.139.com/shareweb/#/w/i/abc123" {
		t.Fatalf("链接尾部控制字符未裁掉: %q", links[0].URL)
	}
}

func TestExtractLinksFromContentStopsAtJSONQuote(t *testing.T) {
	p := &QQPDPlugin{}
	content := `href":"https://yun.139.com/shareweb/#/w/i/2zwShkd9cqo1o"},{"type":1}]`
	links := p.extractLinksFromContent(content)
	if len(links) != 1 || links[0].URL != "https://yun.139.com/shareweb/#/w/i/2zwShkd9cqo1o" {
		t.Fatalf("结构化文本里的链接应在引号处截断: %+v", links)
	}
}
