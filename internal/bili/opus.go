package bili

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// PostRef uses strings because dynamic IDs exceed JSON's safe integer range.
type PostRef struct {
	OpusID string
	CVID   string
}

type PostBodyService interface {
	PostBody(context.Context, PostRef) (PostBody, error)
}

type PostBody struct {
	Title  string      `json:"title"`
	Blocks []PostBlock `json:"blocks"`
	Images []string    `json:"images,omitempty"`
}

type PostBlock struct {
	Kind       string    `json:"kind"` // paragraph, heading, quote, image
	Runs       []PostRun `json:"runs,omitempty"`
	ImageIndex int       `json:"imageIndex,omitempty"` // zero-based in Images
	Ratio      float32   `json:"ratio,omitempty"`
}

type PostRun struct {
	Text     string `json:"text"`
	URL      string `json:"url,omitempty"`
	EmoteURL string `json:"emoteUrl,omitempty"`
}

var errEmptyPost = errors.New("bili: no readable post content")

func (c *Client) PostBody(ctx context.Context, ref PostRef) (PostBody, error) {
	if id, err := strconv.ParseUint(ref.OpusID, 10, 64); err == nil && id > 0 {
		// sunflowerStyle keeps headings and quotes separate from plain text.
		data, _, err := c.getAPI(ctx, "/x/polymer/web-dynamic/v1/opus/detail", map[string]string{
			"id": ref.OpusID, "features": "htmlNewStyle,articleEnhance,cardsEnhance,sunflowerStyle",
		}, false, "https://www.bilibili.com/opus/"+ref.OpusID)
		var reply struct {
			Item struct {
				Modules []struct {
					Top struct {
						Display struct{ Album opusAlbum }
					} `json:"module_top"`
					Title   struct{ Text string }                `json:"module_title"`
					Content struct{ Paragraphs []opusParagraph } `json:"module_content"`
				}
			}
			Fallback struct {
				Type int
				ID   flexString
			}
		}
		if err == nil {
			err = json.Unmarshal(data, &reply)
		}
		if err != nil && (ref.CVID == "" || ctx.Err() != nil) {
			return PostBody{}, err
		}
		if err == nil {
			var body PostBody
			for _, m := range reply.Item.Modules {
				body.Title = cmp.Or(body.Title, m.Title.Text)
				body.paragraphs(m.Content.Paragraphs, "paragraph")
			}
			// Short posts put their photos in the top album, separate from the caption.
			for _, m := range reply.Item.Modules {
				body.album(m.Top.Display.Album)
			}
			if len(body.Blocks) > 0 {
				return body, nil
			}
			if reply.Fallback.Type == 2 {
				ref.CVID = cmp.Or(string(reply.Fallback.ID), ref.CVID)
			}
		}
	}
	if id, err := strconv.ParseUint(ref.CVID, 10, 64); err != nil || id == 0 {
		return PostBody{}, errEmptyPost
	}
	data, _, err := c.getAPI(ctx, "/x/article/view", map[string]string{"id": ref.CVID}, false, defaultReferer)
	if err != nil {
		return PostBody{}, err
	}
	var article struct {
		Title, Content string
		Opus           struct {
			Content struct{ Paragraphs []opusParagraph }
		}
	}
	if err := json.Unmarshal(data, &article); err != nil {
		return PostBody{}, err
	}
	body := PostBody{Title: article.Title}
	body.paragraphs(article.Opus.Content.Paragraphs, "paragraph")
	if len(body.Blocks) == 0 {
		body.articleHTML(article.Content)
	}
	if len(body.Blocks) == 0 {
		return PostBody{}, errEmptyPost
	}
	return body, nil
}

type opusNode struct {
	Word struct{ Words string }
	Link struct {
		Text string `json:"show_text"`
		URL  string `json:"link"`
	}
	Emote struct {
		Text string `json:"raw_text"`
	}
	Rich struct {
		Text     string
		Original string `json:"orig_text"`
		URL      string `json:"jump_url"`
		Emoji    *struct {
			IconURL string `json:"icon_url"`
		} `json:"emoji"`
	}
}

type opusAlbum struct {
	Pics []struct {
		URL, Comment  string
		Width, Height int
	}
}

func (b *PostBody) album(album opusAlbum) {
	for _, pic := range album.Pics {
		b.image(pic.URL, pic.Width, pic.Height)
		if pic.Comment != "" {
			b.text("quote", []PostRun{{Text: pic.Comment}})
		}
	}
}

type opusParagraph struct {
	Text, Heading struct{ Nodes []opusNode }
	Format        struct {
		Heading int `json:"heading_type"`
	}
	Blockquote struct {
		Children []opusParagraph
		Nodes    []opusNode
	}
	Pic  opusAlbum
	List struct {
		Items    []struct{ Nodes []opusNode }
		Children []struct{ Children []opusParagraph }
	}
	Code struct{ Text string }
}

func (b *PostBody) paragraphs(ps []opusParagraph, kind string) {
	for _, p := range ps {
		style, nodes := kind, p.Text.Nodes
		if len(p.Heading.Nodes) > 0 {
			style, nodes = "heading", p.Heading.Nodes
		}
		if p.Format.Heading > 0 {
			style = "heading"
		}
		b.nodes(style, nodes)
		b.nodes("quote", p.Blockquote.Nodes)
		b.paragraphs(p.Blockquote.Children, "quote")
		b.album(p.Pic)
		for _, item := range p.List.Items {
			b.nodes(kind, item.Nodes)
		}
		for _, item := range p.List.Children {
			b.paragraphs(item.Children, kind)
		}
		if p.Code.Text != "" {
			b.text(kind, []PostRun{{Text: p.Code.Text}})
		}
	}
}

func (b *PostBody) nodes(kind string, nodes []opusNode) {
	var runs []PostRun
	for _, n := range nodes {
		text := cmp.Or(n.Word.Words, n.Rich.Text, n.Rich.Original, n.Link.Text, n.Link.URL, n.Emote.Text)
		if text != "" {
			emote := ""
			if n.Rich.Emoji != nil {
				emote = postURL(NormalizeImageURL(n.Rich.Emoji.IconURL))
			}
			runs = append(runs, PostRun{Text: text, URL: postURL(cmp.Or(n.Rich.URL, n.Link.URL)), EmoteURL: emote})
		}
	}
	b.text(kind, runs)
}

func (b *PostBody) text(kind string, runs []PostRun) {
	for _, r := range runs {
		if strings.TrimSpace(r.Text) != "" {
			b.Blocks = append(b.Blocks, PostBlock{Kind: kind, Runs: runs})
			return
		}
	}
}

func postURL(raw string) string {
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	return raw
}

func (b *PostBody) image(raw string, width, height int) {
	u := postURL(NormalizeImageURL(raw))
	if u == "" {
		return
	}
	block := PostBlock{Kind: "image", ImageIndex: len(b.Images)}
	if width > 0 && height > 0 {
		block.Ratio = float32(width) / float32(height)
	}
	b.Images = append(b.Images, u)
	b.Blocks = append(b.Blocks, block)
}

// Older columns have only HTML in content. Extract the visible parts, never
// execute markup or load embedded frames.
func (b *PostBody) articleHTML(content string) {
	doc, err := html.Parse(strings.NewReader(content))
	if err != nil {
		return
	}
	var runs []PostRun
	flush := func(kind string) {
		b.text(kind, runs)
		runs = nil
	}
	var walk func(*html.Node, string, string)
	walk = func(n *html.Node, kind, link string) {
		if n.Type == html.TextNode {
			runs = append(runs, PostRun{Text: n.Data, URL: link})
			return
		}
		if n.Type == html.ElementNode {
			attr := func(key string) string {
				for _, a := range n.Attr {
					if a.Key == key {
						return a.Val
					}
				}
				return ""
			}
			switch n.Data {
			case "head", "script", "style", "iframe", "noscript":
				return
			case "a":
				link = postURL(attr("href"))
			case "br":
				runs = append(runs, PostRun{Text: "\n"})
			case "img":
				flush(kind)
				w, _ := strconv.Atoi(attr("width"))
				h, _ := strconv.Atoi(attr("height"))
				b.image(cmp.Or(attr("data-src"), attr("src")), w, h)
			case "h1", "h2", "h3", "h4", "h5", "h6", "blockquote", "div", "p", "li", "figure", "figcaption":
				flush(kind)
				if n.Data[0] == 'h' {
					kind = "heading"
				} else if n.Data == "blockquote" {
					kind = "quote"
				}
				defer flush(kind)
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child, kind, link)
		}
	}
	walk(doc, "paragraph", "")
	flush("paragraph")
}
