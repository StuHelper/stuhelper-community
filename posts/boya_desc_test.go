package posts

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestNormalizeBoyaDescriptionPreservesOnlyPublicRichText(t *testing.T) {
	raw := `<div style="background-color:white" id="sample"><p class="unused">甲 &amp; <span>乙</span></p>
<div><a href="data:fixture">无效链接</a><a href="https://fixture.invalid/page" onclick="fixture">公开链接</a></div>
<table style="width:1px"><tr><td>表</td><td>格</td></tr></table>
<script>隐藏脚本</script><style>隐藏样式</style><svg><text>隐藏图形</text></svg><form>隐藏表单</form><!--隐藏注释-->
<img src="/sscv/viewImage?file=/fileupload/img/a.png&amp;v=1" alt="封面 &quot;图&quot;" style="width:100%">
<img src="http://one.invalid/other.png"><img src="https://fixture.invalid/cover.png"><img src="https://fixture.invalid/cover.png">
<img src="/ueditor/spacer.GIF"><img src="/sscv/viewImage?file=%2Ffileupload%2Fspacer.gif"><img src="blob:fixture">
<img src="//fixture.invalid/scheme-relative"><img src="data:fixture"><img src="vbscript:fixture"><img src=" "></div>`
	got, err := NormalizeBoyaDescription(raw, "https://one.invalid")
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != "甲 & 乙\n无效链接公开链接\n表 格" {
		t.Fatalf("plain description = %q", got.Text)
	}
	for _, part := range []string{"<p>甲 &amp; 乙</p>", `<a href="https://fixture.invalid/page">公开链接</a>`, "<td>表</td>",
		`https://one.invalid/sscv/viewImage?file=/fileupload/img/a.png&amp;v=1`, `alt="封面 &#34;图&#34;"`} {
		if !strings.Contains(got.HTML, part) {
			t.Errorf("missing %q from %s", part, got.HTML)
		}
	}
	for _, part := range []string{"style=", "class=", " id=", "onclick=", "<span", "<div", "<script", "<svg", "隐藏", "blob:", "data:", "vbscript:", "spacer", "scheme-relative"} {
		if strings.Contains(got.HTML, part) {
			t.Errorf("retained %q in %s", part, got.HTML)
		}
	}
	wantImages := []string{
		"https://one.invalid/sscv/viewImage?file=/fileupload/img/a.png&v=1",
		"https://one.invalid/other.png", "https://fixture.invalid/cover.png",
	}
	if !reflect.DeepEqual(got.Images, wantImages) {
		t.Fatalf("images = %v, want %v", got.Images, wantImages)
	}
}

func TestNormalizeBoyaDescriptionLimitsAndBalancesHTML(t *testing.T) {
	raw := `<p><strong>` + strings.Repeat("码&", 33000) + `</strong></p>`
	got, err := NormalizeBoyaDescription(raw, "https://one.invalid")
	if err != nil || utf8.RuneCountInString(got.Text) != 16000 || utf8.RuneCountInString(got.HTML) > 32000 ||
		!strings.HasPrefix(got.HTML, "<p><strong>") || !strings.HasSuffix(got.HTML, "</strong></p>") {
		t.Fatalf("bounded introduction text runes %d, HTML runes %d, error %v", utf8.RuneCountInString(got.Text), utf8.RuneCountInString(got.HTML), err)
	}

	var photos strings.Builder
	for i := range 21 {
		photos.WriteString(`<img src="https://fixture.invalid/` + strings.Repeat("x", i+1) + `.png">`)
	}
	got, err = NormalizeBoyaDescription(photos.String(), "")
	if err != nil || len(got.Images) != 20 || got.Images[19] != "https://fixture.invalid/"+strings.Repeat("x", 20)+".png" {
		t.Fatalf("bounded image list = %v, %v", got.Images, err)
	}
	got, err = NormalizeBoyaDescription("  纯文本 &amp; 空格\n\n  第二行  ", "")
	if err != nil || got.Text != "纯文本 & 空格\n第二行" || got.HTML != "" || len(got.Images) != 0 {
		t.Fatalf("plain input = %+v, %v", got, err)
	}
}

func TestBoyaImageOriginsAreSchoolScoped(t *testing.T) {
	const raw = `<img src="/course.png"><img src="http://one.invalid/demo.png">`
	for _, tc := range []struct {
		origin string
		images []string
	}{
		{"https://one.invalid", []string{"https://one.invalid/course.png", "https://one.invalid/demo.png"}},
		{"https://two.invalid", []string{"https://two.invalid/course.png", "http://one.invalid/demo.png"}},
		{"", []string{"http://one.invalid/demo.png"}},
	} {
		got, err := NormalizeBoyaDescription(raw, tc.origin)
		if err != nil || !reflect.DeepEqual(got.Images, tc.images) {
			t.Fatalf("%s: %+v %v", tc.origin, got, err)
		}
	}
	for _, origin := range []string{"http://origin.invalid", "https://id@origin.invalid", "//origin.invalid", "https://origin.invalid/path", "https://origin.invalid?q=x"} {
		if _, err := NormalizeBoyaDescription(raw, origin); err == nil {
			t.Fatalf("invalid origin accepted %q", origin)
		}
	}
}
