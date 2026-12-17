package qqpd

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestExtractKoulingItems(t *testing.T) {
	text := "多喜一家人 34集 4K完结\n/*99Hgc7ZCKQoW:/\n《疾风劲草》第01集\n/*疾风劲草口令:/"
	items := extractKoulingItems(text)
	if len(items) != 2 {
		t.Fatalf("期望 2 个口令，得到 %d: %+v", len(items), items)
	}
	if items[0].Code != "99Hgc7ZCKQoW" || items[0].CodeType != 1 {
		t.Fatalf("第一条口令/类型不对: %+v", items[0])
	}
	if !strings.Contains(items[0].Title, "多喜一家人") {
		t.Fatalf("口令标题应取紧邻的上一行，得到 %q", items[0].Title)
	}
	if items[1].Code != "疾风劲草口令" || items[1].CodeType != 2 {
		t.Fatalf("中文口令应判为 type 2: %+v", items[1])
	}
}

func TestKLAESRoundTrip(t *testing.T) {
	plain := "<getOutLinkInfoV6><x>疾风劲草</x></getOutLinkInfoV6>"
	enc := klAESEncrypt([]byte(klKey), plain)
	if enc == "" {
		t.Fatal("encrypt failed")
	}
	if got := klAESDecrypt([]byte(klKey), enc); got != plain {
		t.Fatalf("解密不一致: %q", got)
	}
}

func TestExtractResultInfoWithKouling(t *testing.T) {
	infoXML := `<getOutLinkInfoV6><getOutLinkInfoRsp><password>abcd</password><lkName>疾风劲草</lkName></getOutLinkInfoRsp></getOutLinkInfoV6>`
	genXML := `<getOutLinkGeneralV4><getOutLinkGeneralRsp><url>https://yun.139.com/shareweb/#/w/i/2zwSjQp7NeKu4</url><linkID>link-1</linkID><lkName>疾风劲草</lkName></getOutLinkGeneralRsp></getOutLinkGeneralV4>`
	listJSON := `{"data":{"caLst":[],"coLst":[{"coName":"疾风劲草.S01E01.mp4","coType":1},{"coName":"疾风劲草.S01E02.mp4","coType":1}]}}`

	instance := newTestQQPD(t, func(request *http.Request) (*http.Response, error) {
		path := request.URL.Path
		switch {
		case strings.Contains(path, "getOutLinkInfoV6"):
			return testHTTPResponse(listJSON), nil
		case strings.Contains(path, "saes_CYOutLink"):
			return testHTTPResponse(klAESEncrypt([]byte(klKey), genXML)), nil
		default:
			return testHTTPResponse(klAESEncrypt([]byte(klKey), infoXML)), nil
		}
	})

	item := map[string]interface{}{
		"title":       "名称：疾风劲草",
		"content":     "疾风劲草 第01集\n/*99Hgc7ZCKQoW:/",
		"create_time": "1750000000",
	}
	res := instance.extractResultInfo(item, "617710754055303349", 0, "疾风劲草")
	if len(res.Links) != 1 {
		t.Fatalf("期望口令换出 1 条链接，得到 %d: %+v", len(res.Links), res.Links)
	}
	if res.Links[0].Type != "mobile" || res.Links[0].URL != "https://yun.139.com/shareweb/#/w/i/2zwSjQp7NeKu4" || res.Links[0].Password != "abcd" {
		t.Fatalf("口令链接不对: %+v", res.Links[0])
	}
	if !strings.HasSuffix(res.Title, "全2集") {
		t.Fatalf("标题应补上「全2集」后缀，得到 %q", res.Title)
	}
}

func TestExtractResultInfoSkipsEmptyKoulingBody(t *testing.T) {
	instance := newTestQQPD(t, func(request *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusBadGateway, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	item := map[string]interface{}{"title": "测试", "content": "测试\n/*badcode:/"}
	res := instance.extractResultInfo(item, "1", 0, "测试")
	if len(res.Links) != 0 {
		t.Fatalf("换链失败时不应产生链接: %+v", res.Links)
	}
}
