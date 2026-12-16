package engine

import (
	"encoding/json"
	"strings"
	"testing"
)

const uiSample = `Intro paragraph.

<Sequence>
  <Step subtitle="Tune first" title="Hold the Guitar">
    Sit up straight.
    * keep the thumb behind the neck
  </Step>
  <Step title="Learn Chords">
    Start with **Em** and **Am**.
  </Step>
</Sequence>

<Carousel>
  <Video component_placeholder_id="youtube_video_0" count="3" query="beginner guitar" source="youtube"/>
</Carousel>

<TemplateWidget header_title="Gear" templateName="checklist" component_placeholder_id="im_1">
` + "```json" + `
{"items":[{"id":"1","label":"Tuner","sublines":["clip-on"],"checked":false},{"id":"2","label":"Picks","checked":true}]}
` + "```" + `
</TemplateWidget>

<FollowUp label="Want a 7-day plan?" query="Give me a 7-day plan."/>

<ElicitationsGroup message="Where would you like to start?">
  <Elicitation label="Pick a guitar" query="Help me pick a guitar."/>
  <Elicitation label="Read tabs &amp; charts" query="How do I read tabs?"/>
</ElicitationsGroup>`

const uiWant = `Intro paragraph.

**1. Hold the Guitar** — Tune first

Sit up straight.
* keep the thumb behind the neck

**2. Learn Chords**

Start with **Em** and **Am**.

- [Lesson One](http://www.youtube.com/watch?v=a) — Andy
- [Lesson Two](http://www.youtube.com/watch?v=b)

**Gear**

- [ ] Tuner — clip-on
- [x] Picks

Want a 7-day plan?

Where would you like to start?
- Pick a guitar
- Read tabs & charts`

var uiSampleVideos = [][]uiVideo{{
	{Title: "Lesson One", URL: "http://www.youtube.com/watch?v=a", Channel: "Andy"},
	{Title: "Lesson Two", URL: "http://www.youtube.com/watch?v=b"},
}}

func TestRenderUIMarkup(t *testing.T) {
	if got := renderUIMarkup(uiSample, uiSampleVideos, true); got != uiWant {
		t.Fatalf("渲染结果不对:\n%s", got)
	}
}

// 流式逐字喂进去，每一步的输出都必须是最终输出的前缀（deltaTracker 才能正确 diff），
// 且最后一步等于最终输出。
func TestRenderUIMarkupStreamingPrefix(t *testing.T) {
	final := renderUIMarkup(uiSample, uiSampleVideos, true)
	for i := 1; i <= len(uiSample); i++ {
		got := renderUIMarkup(uiSample[:i], uiSampleVideos, false)
		if !strings.HasPrefix(final, got) {
			t.Fatalf("前 %d 字节的输出不是最终输出的前缀:\n%q", i, got)
		}
		if strings.Contains(got, "<") {
			t.Fatalf("前 %d 字节的输出漏出了标签:\n%q", i, got)
		}
	}
	if got := renderUIMarkup(uiSample, uiSampleVideos, false); got != final {
		t.Fatalf("完整输入的流式输出跟最终输出不一致:\n%q", got)
	}
}

// 代码围栏里的标签、未知标签、不在行首的标签都不动。
func TestRenderUIMarkupLeavesOtherTagsAlone(t *testing.T) {
	in := "Here is JSX:\n```jsx\n<Carousel>\n  <Video src=\"a.mp4\"/>\n</Carousel>\n```\n<MyWidget title=\"x\"/>\ntext <FollowUp label=\"a\"/>"
	if got := renderUIMarkup(in, nil, true); got != in {
		t.Fatalf("不该改动:\n%s", got)
	}
}

// 结构残缺的块（上游中途重启生成会把半截标签和新回答混在一起）原样保留，不吞掉中间的正文。
func TestRenderUIMarkupMalformedKept(t *testing.T) {
	in := "<Carousel>\n  <Video component_placeholder_id=\"youtube_video_0\" query=\"half\nNew answer starts here.\n</Carousel>"
	if got := renderUIMarkup(in, nil, true); got != in {
		t.Fatalf("残缺块应原样保留:\n%s", got)
	}
	unclosed := "a\n<Sequence>\n  <Step title=\"x\">\n    body"
	if got := renderUIMarkup(unclosed, nil, true); got != unclosed {
		t.Fatalf("没闭合的块应原样保留:\n%s", got)
	}
	if got := renderUIMarkup(unclosed, nil, false); got != "a" {
		t.Fatalf("流式下没闭合的块应扣住:\n%q", got)
	}
}

// 视频对不上数据时整块丢掉，不留空行堆。
func TestRenderUIMarkupCarouselWithoutVideos(t *testing.T) {
	in := "before\n\n<Carousel>\n  <Video component_placeholder_id=\"youtube_video_0\"/>\n</Carousel>\n\nafter"
	if got := renderUIMarkup(in, nil, true); got != "before\n\nafter" {
		t.Fatalf("got %q", got)
	}
}

func TestVideosInLine(t *testing.T) {
	video := []interface{}{"Title A", "id", "http://www.youtube.com/watch?v=a", "Chan", nil}
	cand := make([]interface{}, 13)
	cand[0] = "rc_1"
	cand[1] = []interface{}{"text"}
	cand[12] = []interface{}{nil, nil, nil, nil, []interface{}{
		[]interface{}{nil, nil, nil, nil, []interface{}{[]interface{}{video}}},
	}}
	inner := make([]interface{}, 5)
	inner[4] = []interface{}{cand}
	innerJSON, _ := json.Marshal(inner)
	line, _ := json.Marshal([]interface{}{[]interface{}{"wrb.fr", nil, string(innerJSON)}})
	got := videosInLine(string(line))
	if len(got) != 1 || len(got[0]) != 1 || got[0][0] != (uiVideo{"Title A", "http://www.youtube.com/watch?v=a", "Chan"}) {
		t.Fatalf("got %+v", got)
	}
}

// 生图占位链在任何位置都去掉；流式逐字喂时不吐出半条链，且每步都是最终输出的前缀。
func TestStripImagePlaceholders(t *testing.T) {
	in := "Here you go:\n\nhttp://googleusercontent.com/image_generation_content/0_480\n\nand another http://googleusercontent.com/image_generation_content/1 done\nhttp://googleusercontent.com/image_generation_content/2_7"
	want := "Here you go:\n\n\nand another done\n"
	final := stripImagePlaceholders(in, true)
	if final != want {
		t.Fatalf("got %q", final)
	}
	for i := 1; i <= len(in); i++ {
		got := stripImagePlaceholders(in[:i], false)
		if !strings.HasPrefix(final, got) {
			t.Fatalf("前 %d 字节的输出不是最终输出的前缀: %q", i, got)
		}
		if strings.Contains(got, "googleusercontent") || strings.HasSuffix(got, "http") {
			t.Fatalf("前 %d 字节漏出半条占位链: %q", i, got)
		}
	}
	// 普通链接不动
	plain := "see http://example.com/x"
	if got := stripImagePlaceholders(plain, true); got != plain {
		t.Fatalf("got %q", got)
	}
}

func TestRenderUIMarkupSteps(t *testing.T) {
	in := "Intro.\n\n<Steps>\n  <Step subtitle=\"1 min\" title=\"Open the panel\">\n    Click **Extensions**.\n  </Step>\n  <Step title=\"Install\">\n    Press install.\n  </Step>\n</Steps>"
	seq := strings.ReplaceAll(strings.ReplaceAll(in, "<Steps>", "<Sequence>"), "</Steps>", "</Sequence>")
	got, want := renderUIMarkup(in, nil, true), renderUIMarkup(seq, nil, true)
	if got != want || strings.Contains(got, "<Step") {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestRenderUIMarkupImageTagsStripResolveAndStreamingPrefix(t *testing.T) {
	// 1. Exact pattern from screenshot: unresolved image_agent_tag stripped cleanly without leaking XML.
	in := "Chủ tịch nước là ông **Tô Lâm**.\n<Image src=\"image_agent_tag_15984987537130014243\" alt=\"Chân dung\" caption=\"Tổng Bí thư\" />\nÔng được Quốc hội bầu."
	want := "Chủ tịch nước là ông **Tô Lâm**.\nÔng được Quốc hội bầu."
	final := renderUIMarkup(in, nil, true)
	if final != want {
		t.Fatalf("unresolved standalone Image = %q, want %q", final, want)
	}
	for i := 1; i <= len(in); i++ {
		got := renderUIMarkup(in[:i], nil, false)
		if !strings.HasPrefix(final, got) {
			t.Fatalf("prefix %d bytes broken: got %q not prefix of %q", i, got, final)
		}
		if strings.Contains(got, "<Image") || strings.Contains(got, "image_agent_tag") {
			t.Fatalf("prefix %d bytes leaked Image tag: %q", i, got)
		}
	}

	// 2. Resolved image via images map or direct https URL -> Markdown image.
	resolved := renderUIMarkupWithImages(
		"Intro\n<Image src=\"image_agent_tag_42\" alt=\"Chân dung\" caption=\"Caption\" />\nOutro",
		nil,
		map[string]string{"image_agent_tag_42": "https://example.com/portrait.jpg"},
		true,
	)
	wantResolved := "Intro\n![Chân dung](https://example.com/portrait.jpg)\nOutro"
	if resolved != wantResolved {
		t.Fatalf("resolved Image = %q, want %q", resolved, wantResolved)
	}

	directURL := renderUIMarkup(
		"<Image src=\"https://example.com/direct.png\" caption=\"Direct\" />",
		nil,
		true,
	)
	if directURL != "![Direct](https://example.com/direct.png)" {
		t.Fatalf("direct https Image = %q", directURL)
	}

	// 3. Inline Image mid-line stripped with prefix safety; Image inside code fence preserved verbatim.
	inlineAndFence := "Before <Image src=\"image_agent_tag_9\" alt=\"x\" /> after.\n```jsx\n<Image src=\"image_agent_tag_9\" alt=\"keep\" />\n```"
	wantInline := "Before after.\n```jsx\n<Image src=\"image_agent_tag_9\" alt=\"keep\" />\n```"
	gotInline := renderUIMarkup(inlineAndFence, nil, true)
	if gotInline != wantInline {
		t.Fatalf("inline+fence = %q, want %q", gotInline, wantInline)
	}
	for i := 1; i <= len(inlineAndFence); i++ {
		got := renderUIMarkup(inlineAndFence[:i], nil, false)
		if !strings.HasPrefix(wantInline, got) {
			t.Fatalf("inline prefix %d bytes broken: got %q not prefix of %q", i, got, wantInline)
		}
	}

	// 4. imagesInLine extracts agent tag -> https URL mapping from wrb.fr frame.
	cand := make([]interface{}, 13)
	cand[0] = "rc_1"
	cand[1] = []interface{}{"text"}
	cand[12] = []interface{}{nil, []interface{}{
		[]interface{}{"image_agent_tag_99", []interface{}{"https://images.example.com/p.webp"}},
	}}
	inner := make([]interface{}, 5)
	inner[4] = []interface{}{cand}
	innerJSON, _ := json.Marshal(inner)
	line, _ := json.Marshal([]interface{}{[]interface{}{"wrb.fr", nil, string(innerJSON)}})
	imgMap := imagesInLine(string(line))
	if imgMap["image_agent_tag_99"].Thumb != "https://images.example.com/p.webp" {
		t.Fatalf("imagesInLine = %+v, want image_agent_tag_99 URL", imgMap)
	}
}

func TestRenderUIMarkupLeadingImageTagWithTrailingTextOnSameLine(t *testing.T) {
	input := `<Image src="image_agent_tag_1" alt="Portrait" /> Trailing explanation on the same line.`
	want := "Trailing explanation on the same line."
	if got := renderUIMarkup(input, nil, true); got != want {
		t.Fatalf("leading Image + trailing text (final=true) = %q, want %q", got, want)
	}
	if got := renderUIMarkup(input, nil, false); got != want {
		t.Fatalf("leading Image + trailing text (final=false) = %q, want %q", got, want)
	}
	resolved := renderUIMarkupWithImages(input, nil, map[string]string{
		"image_agent_tag_1": "https://example.com/a.jpg",
	}, true)
	wantResolved := "![Portrait](https://example.com/a.jpg) Trailing explanation on the same line."
	if resolved != wantResolved {
		t.Fatalf("leading resolved Image + trailing text = %q, want %q", resolved, wantResolved)
	}
}

func TestRenderUIMarkupTimeline(t *testing.T) {
	in := "Note that the school week runs **Sunday to Thursday**.\n\n<Timeline>\n" +
		"<TimelineEvent title=\"Term 2 starts (Winter Term)\" time=\"4 January 2027\">\n" +
		"Students return after the winter break.\nRamadan runs from 8 February to 4 March.\n" +
		"</TimelineEvent>\n" +
		"<TimelineEvent title=\"Spring Term Break\" time=\"7 – 16 March 2027\">\n" +
		"Ten-day break between Term 2 and Term 3.\n" +
		"</TimelineEvent>\n" +
		"<TimelineEvent title=\"Last day &amp; prizegiving\"/>\n" +
		"</Timeline>\n\nAfter."
	want := "Note that the school week runs **Sunday to Thursday**.\n\n" +
		"- **Term 2 starts (Winter Term)**\n  *4 January 2027*\n\n" +
		"  Students return after the winter break.\n  Ramadan runs from 8 February to 4 March.\n\n" +
		"- **Spring Term Break**\n  *7 – 16 March 2027*\n\n" +
		"  Ten-day break between Term 2 and Term 3.\n\n" +
		"- **Last day & prizegiving**\n\nAfter."
	if got := renderUIMarkupData(in, uiFrameData{}, true); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	final := renderUIMarkupData(in, uiFrameData{}, true)
	for i := 1; i <= len(in); i++ {
		got := renderUIMarkupData(in[:i], uiFrameData{}, false)
		if !strings.HasPrefix(final, got) || strings.Contains(got, "<Timeline") {
			t.Fatalf("prefix %d bytes: %q", i, got)
		}
	}
	bad := "<Timeline>\n<TimelineEvent title=\"a\" time=\"b\">\nx\n</TimelineEvent>\nstray text\n</Timeline>"
	if got := renderUIMarkupData(bad, uiFrameData{}, true); got != bad {
		t.Fatalf("malformed block kept: %q", got)
	}
}

var uiImageEntries = []string{
	`[[["https://virtualtours-assets.parliament.uk/elizabeth-tower/assets/images/facebook.jpg?v=1.6"],null,1260,630],[["https://virtualtours-assets.parliament.uk/elizabeth-tower/index.html"],"Big Ben | Virtual Tour",7,null,null,"UK Parliament"],null,[["https://encrypted-tbn0.gstatic.com/images?q=tbn:ANd9GcT78GIW05Sf40bWozYxnnxWAatinTkeyy0PxjOKSJ9sM1Gq6R58YbJWW4hT&s=10"],null,447,223],null,null,null,["http://googleusercontent.com/image_agent_tag_3219832779690115382",null,"Big Ben Elizabeth Tower London_iss_1",null,null,1]]`,
	`[[["https://www.europeanheritageawards.eu/wp-content/uploads/2026/04/HA2026-UK-Elizabeth-Tower-Big-Ben-scaled.jpg"],null,2560,1920],[["https://www.europeanheritageawards.eu/winners/elizabeth-tower-big-ben/"],"Elizabeth Tower - Big Ben - European Heritage Awards / Europa ...",7,null,null,"European Heritage Awards / Europa Nostra Awards"],null,[["https://encrypted-tbn0.gstatic.com/images?q=tbn:ANd9GcQOkMYP3kdNLQypnxWwsiLdnbBrQoU3a0ECIR1UUt-OnIOReAHioLA1-J8&s=10"],null,640,480],null,null,null,["http://googleusercontent.com/image_agent_tag_3219832779690117396",null,"Big Ben Elizabeth Tower London",null,null,1]]`,
	`[[["https://encrypted-tbn2.gstatic.com/licensed-image?q=tbn:ANd9GcQhbEC32P8v8ul2CnmEx5OlM5QDoNxP93p2Q6bcpEqMMgsPlS3z16bsH9UvDwehwsbqktJmQqMof5VA6EA"],null,1360,2048,null,null,null,null,"getty:477339659","getty","Getty Images",null,null,null,"anmalkov"],[["https://www.gettyimages.com/detail/photo/lighting-the-eiffel-tower-july-31-2011-in-paris-royalty-free-image/477339659"],"",8],null,[["https://encrypted-tbn2.gstatic.com/licensed-image?q=tbn:ANd9GcQhbEC32P8v8ul2CnmEx5OlM5QDoNxP93p2Q6bcpEqMMgsPlS3z16bsH9UvDwehwsbqktJmQqMof5VA6EA"],null,1360,2048],null,null,null,["http://googleusercontent.com/image_agent_tag_1733091010594445788",null,"Eiffel Tower illuminated at night golden lights",null,null,1]]`,
}

func uiFrameWithImages(t *testing.T, text string) string {
	t.Helper()
	var entries []interface{}
	for _, s := range uiImageEntries {
		var e interface{}
		if err := json.Unmarshal([]byte(s), &e); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, e)
	}
	cand := make([]interface{}, 13)
	cand[0] = "rc_1"
	cand[1] = []interface{}{text}
	cand[12] = []interface{}{nil, entries}
	inner := make([]interface{}, 5)
	inner[4] = []interface{}{cand}
	innerJSON, _ := json.Marshal(inner)
	line, _ := json.Marshal([]interface{}{[]interface{}{"wrb.fr", nil, string(innerJSON)}})
	return string(line)
}

const uiImageText = `Completed in 1859.

<Image alt="Close-up view of the restored Elizabeth Tower clock face and spire" caption="Elizabeth Tower clock face" src="image_agent_tag_3219832779690117396"/>

---

<Image alt="The Eiffel Tower glowing in golden illumination" caption="Golden illumination and summit beacon" src="image_agent_tag_1733091010594445788"/>

<Image alt="Missing one" caption="Not in this frame" src="image_agent_tag_999"/>

<Image alt="e-commerce product photography of a white ceramic mug" src="image_generation_content/6044758292959010225"/>

The end.`

const uiImageWant = `Completed in 1859.

[![Close-up view of the restored Elizabeth Tower clock face and spire](https://encrypted-tbn0.gstatic.com/images?q=tbn:ANd9GcQOkMYP3kdNLQypnxWwsiLdnbBrQoU3a0ECIR1UUt-OnIOReAHioLA1-J8&s=10)](https://www.europeanheritageawards.eu/winners/elizabeth-tower-big-ben/)

*Elizabeth Tower clock face — European Heritage Awards / Europa Nostra Awards*

---

[![The Eiffel Tower glowing in golden illumination](https://encrypted-tbn2.gstatic.com/licensed-image?q=tbn:ANd9GcQhbEC32P8v8ul2CnmEx5OlM5QDoNxP93p2Q6bcpEqMMgsPlS3z16bsH9UvDwehwsbqktJmQqMof5VA6EA)](https://www.gettyimages.com/detail/photo/lighting-the-eiffel-tower-july-31-2011-in-paris-royalty-free-image/477339659)

*Golden illumination and summit beacon — Getty Images*

*Not in this frame*

The end.`

func TestRenderUIImages(t *testing.T) {
	got := renderedTextsInLine(uiFrameWithImages(t, uiImageText), true)
	if len(got) != 1 || got[0] != uiImageWant {
		t.Fatalf("got:\n%s", strings.Join(got, "\n====\n"))
	}
}

func TestRenderUIImagesStreamingPrefix(t *testing.T) {
	for i := 1; i <= len(uiImageText); i++ {
		got := renderedTextsInLine(uiFrameWithImages(t, uiImageText[:i]), false)
		if len(got) != 1 {
			t.Fatalf("prefix %d bytes: %d parts", i, len(got))
		}
		if !strings.HasPrefix(uiImageWant, got[0]) {
			t.Fatalf("prefix %d bytes broken:\n%s", i, got[0])
		}
		if strings.Contains(got[0], "<Image") || strings.Contains(got[0], "<Ima") {
			t.Fatalf("prefix %d bytes leaked tag:\n%s", i, got[0])
		}
	}
}

func TestImagesInLine(t *testing.T) {
	got := imagesInLine(uiFrameWithImages(t, "x"))
	if len(got) != 3 {
		t.Fatalf("got %d images: %+v", len(got), got)
	}
	if g := got["image_agent_tag_3219832779690115382"]; g.Credit != "UK Parliament" ||
		g.Page != "https://virtualtours-assets.parliament.uk/elizabeth-tower/index.html" {
		t.Errorf("web image: %+v", g)
	}
	if g := got["image_agent_tag_1733091010594445788"]; g.Credit != "Getty Images" ||
		!strings.HasPrefix(g.Thumb, "https://encrypted-tbn2.gstatic.com/licensed-image?") {
		t.Errorf("licensed image: %+v", g)
	}
}

func TestRenderUIImageEdges(t *testing.T) {
	unknown := `<Image alt="a" src="something_else_1"/>`
	if got := renderUIMarkupData(unknown, uiFrameData{}, true); got != unknown {
		t.Errorf("unknown src should stay intact: %q", got)
	}
	fenced := "```jsx\n<Image alt=\"a\" src=\"image_agent_tag_1\"/>\n```"
	if got := renderUIMarkupData(fenced, uiFrameData{}, true); got != fenced {
		t.Errorf("fenced code should stay intact: %q", got)
	}
	data := uiFrameData{images: map[string]uiImage{"image_agent_tag_1": {
		Thumb: "https://t.example/x y", Page: "https://en.wikipedia.org/wiki/Big_Ben_(disambiguation)"}}}
	got := renderUIMarkupData(`<Image alt="a [b] *c*" caption="x*y" src="http://googleusercontent.com/image_agent_tag_1"/>`, data, true)
	want := `[![a \[b\] \*c\*](https://t.example/x%20y)](https://en.wikipedia.org/wiki/Big_Ben_%28disambiguation%29)` +
		"\n\n*x\\*y*"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestRenderUIImageGenerationTagOnly(t *testing.T) {
	for _, in := range []string{
		`<Image alt="product photo of a red apple on a white table" src="image_generation_content/5187112988395251214"/>`,
		`<Image alt="a mug" src="http://googleusercontent.com/image_generation_content/5187112988395251214"/>` + "\n",
	} {
		if got := renderUIMarkupData(in, uiFrameData{}, true); strings.TrimSpace(got) != "" {
			t.Errorf("%q -> %q", in, got)
		}
	}
}

func TestStripActionCardPlaceholder(t *testing.T) {
	in := "Playing cheerful music for you!\nhttp://googleusercontent.com/action_card_content/0"
	want := "Playing cheerful music for you!\n"
	final := stripImagePlaceholders(in, true)
	if final != want {
		t.Fatalf("got %q", final)
	}
	for i := 1; i <= len(in); i++ {
		got := stripImagePlaceholders(in[:i], false)
		if !strings.HasPrefix(final, got) {
			t.Fatalf("prefix %d bytes broken: %q", i, got)
		}
		if strings.Contains(got, "googleusercontent") || strings.HasSuffix(got, "http") {
			t.Fatalf("prefix %d bytes leaked placeholder: %q", i, got)
		}
	}
	other := "see http://googleusercontent.com/other_content/0"
	if got := stripImagePlaceholders(other, true); got != other {
		t.Fatalf("got %q", got)
	}
}

const uiChartText = `London dominates the UK's urban hierarchy.

<TemplateWidget header_title="Largest UK cities" hide_header="true" templateName="component_library" component_placeholder_id="im_3fed4ff8a1a5a1e7">
` + "```" + `json
{"v": 1, "recipe": "ranking_bars", "children": [{"type": "heading", "title": "Five Largest Cities in the UK", "subtitle": "Core built-up area populations (2026 estimates)"}, {"type": "stack", "gap": "s", "children": [{"type": "progress", "label": "1. London", "value": 9.15, "max": 9.15, "value_label": "9.15M"}, {"type": "progress", "label": "2. Birmingham", "value": 1.18, "max": 9.15, "value_label": "1.18M"}, {"type": "progress", "label": "3. Glasgow", "value": 0.69, "max": 9.15, "value_label": "688K"}, {"type": "progress", "label": "4. Leeds", "value": 0.58, "max": 9.15, "value_label": "579K"}, {"type": "progress", "label": "5. Edinburgh", "value": 0.54, "max": 9.15, "value_label": "543K"}]}, {"type": "text", "text": "World Population Review 2026 built-up area figures.", "tone": "muted"}]}
` + "```" + `
</TemplateWidget>

UK city rankings shift depending on which statistical boundary is used.`

const uiChartWant = `London dominates the UK's urban hierarchy.

**Five Largest Cities in the UK**

*Core built-up area populations (2026 estimates)*

1. London — 9.15M
2. Birmingham — 1.18M
3. Glasgow — 688K
4. Leeds — 579K
5. Edinburgh — 543K

*World Population Review 2026 built-up area figures.*

UK city rankings shift depending on which statistical boundary is used.`

func TestRenderUIComponentLibrary(t *testing.T) {
	final := renderUIMarkupData(uiChartText, uiFrameData{}, true)
	if final != uiChartWant {
		t.Fatalf("got:\n%s", final)
	}
	for i := 1; i <= len(uiChartText); i++ {
		got := renderUIMarkupData(uiChartText[:i], uiFrameData{}, false)
		if !strings.HasPrefix(final, got) {
			t.Fatalf("prefix %d bytes broken:\n%s", i, got)
		}
	}
}

func TestRenderUIComponentLibraryUnknownKept(t *testing.T) {
	js := `{"v":1,"children":[{"type":"heading","title":"T"},{"type":"line_chart","series":[1,2]}]}`
	in := "<TemplateWidget header_title=\"H\" hide_header=\"true\" templateName=\"component_library\">\n```json\n" + js + "\n```\n</TemplateWidget>"
	want := "**H**\n\n```json\n" + js + "\n```"
	if got := renderUIMarkupData(in, uiFrameData{}, true); got != want {
		t.Fatalf("got:\n%s", got)
	}
	ok := `{"v":1,"children":[{"type":"stack","children":[{"type":"progress","label":"A","value":2.5},{"type":"progress","label":"B *x*","value_label":"3"}]},{"type":"text","text":"plain"}]}`
	in = "<TemplateWidget header_title=\"H\" templateName=\"component_library\">\n```json\n" + ok + "\n```\n</TemplateWidget>"
	want = "**H**\n\n- A — 2.5\n- B *x* — 3\n\nplain"
	if got := renderUIMarkupData(in, uiFrameData{}, true); got != want {
		t.Fatalf("got:\n%q", got)
	}
}
