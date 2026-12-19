package app

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	livepkg "douyin/internal/live"
)

type liveChatKind uint8

const (
	liveChatMessage liveChatKind = iota
	liveChatGift
	liveChatSuperChat
	liveChatNotice
)

// liveChatItem is one platform-agnostic entry in a live room's interaction drawer.
type liveChatItem struct {
	Key        any
	Kind       liveChatKind
	User       string
	UserColor  uint32 // optional 0xRRGGBB accent for User
	Badge      string // optional short pill before User (fan medal, platform, or role)
	BadgeColor uint32 // optional 0xRRGGBB accent for Badge
	Text       string
	Color      uint32  // optional 0xRRGGBB accent for Text; 0 or 0xffffff uses pal.text
	GiftName   string  // gift title for liveChatGift
	GiftNum    int     // gift count for liveChatGift
	Price      float64 // SuperChat amount in CNY (0 when omitted)
}

// liveChatDrawerSpec configures a reusable live interaction sidebar shared across
// live streaming platforms.
type liveChatDrawerSpec struct {
	Key                 string
	Width               float32
	Header              func() // optional custom header (e.g. theater anchor bar)
	Title               string
	Connected           bool
	StatusText          string
	OnlineLabel         string // optional popularity / online viewer label
	OnClose             func()
	CloseLabel          string
	List                *ui.ListState
	Items               []liveChatItem
	EmptyOnlineText     string
	EmptyConnectingText string
	// SubHeader, when set, is a row under the header: MyLive's #1–#4, which
	// put the chat on another cell.
	SubHeader func()

	// Bottom composer bar: active when OnSend != nil, Draft != nil, and
	// (CanSend == nil || CanSend()). When inactive, renders ReadOnlyHint if
	// non-empty, or hides the bottom bar completely.
	CanSend      func() bool
	OnSend       func()
	Draft        *string
	Input        *ui.Handle
	Sending      bool
	Placeholder  string
	ReadOnlyHint string
	// ReadOnlyAction, with its label, is a button at the read-only hint's
	// right: 去登录 where signing in lets the chat send.
	ReadOnlyAction      func()
	ReadOnlyActionLabel string
}

func liveChatRGB(rgb uint32, fallback ui.Color) ui.Color {
	c := normalizeDanmakuColor(rgb)
	if c == 0 {
		return fallback
	}
	return ui.RGB(uint8(c>>16), uint8(c>>8), uint8(c))
}

func (a *app) liveChatDrawer(c *ui.Context, spec liveChatDrawerSpec) {
	key := spec.Key
	if key == "" {
		key = "live-chat-drawer"
	}
	width := spec.Width
	if width <= 0 {
		width = 332
	}
	a.panelWidth(ui.Column(c.Key(key)), width).Radius(8).Clip().Background(pal.raised).Border(1, pal.cardBorder).Children(func() {
		if spec.Header != nil {
			spec.Header()
		} else {
			title := spec.Title
			if title == "" {
				title = "直播互动"
			}
			dotColor := pal.faint
			statusText := "连接中…"
			if spec.Connected {
				dotColor = ui.Hex("#59ca73")
				statusText = "弹幕已连接"
			}
			if spec.StatusText != "" {
				statusText = spec.StatusText
			}
			closeLabel := spec.CloseLabel
			if closeLabel == "" {
				closeLabel = "收起互动栏"
			}
			ui.Row(c.Key(key + "-head")).Height(44).PaddingX(14).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tl(title)).FontSize(14).FontWeight(700).TextColor(pal.strong).SingleLine()
				ui.Box(c).Size(6, 6).Radius(3).Background(dotColor)
				ui.Text(c, tl(statusText)).FontSize(11.5).TextColor(pal.faint).SingleLine()
				if spec.OnlineLabel != "" {
					ui.Text(c, tl(spec.OnlineLabel)).FontSize(11.5).TextColor(pal.faint).SingleLine()
				}
				ui.Spacer(c)
				if spec.OnClose != nil {
					if iconButton(c.Key(key+"-close"), iconClose, 14, pal.muted, closeLabel).Clicked() {
						spec.OnClose()
					}
				}
			})
		}
		if spec.SubHeader != nil {
			spec.SubHeader()
		}
		ui.Box(c).Height(1).Background(pal.hairline)

		if len(spec.Items) == 0 || spec.List == nil {
			emptyOnline := spec.EmptyOnlineText
			if emptyOnline == "" {
				emptyOnline = "等待直播间实时弹幕…"
			}
			emptyConnecting := spec.EmptyConnectingText
			if emptyConnecting == "" {
				emptyConnecting = "正在连接直播弹幕服务器…"
			}
			ui.Column(c).Grow(1).Center().Padding(20).Children(func() {
				ui.Text(c, tl(onOff(spec.Connected, emptyOnline, emptyConnecting))).FontSize(12.5).TextColor(pal.faint)
			})
		} else {
			items := spec.Items
			spec.List.FollowEnd = true
			spec.List.KeepOffset = false
			spec.List.Key = func(row int) any {
				if row >= 0 && row < len(items) && items[row].Key != nil {
					return items[row].Key
				}
				return row
			}
			ui.List(c.Key(key+"-list"), spec.List, len(items), func(row int) {
				liveChatRow(c, items[row])
			}).Grow(1)
		}

		canSend := spec.OnSend != nil && spec.Draft != nil && (spec.CanSend == nil || spec.CanSend())
		switch {
		case canSend:
			placeholder := spec.Placeholder
			if placeholder == "" {
				placeholder = "发一条直播弹幕…"
			}
			ui.Box(c).Height(1).Background(pal.hairline)
			ui.Row(c.Key(key+"-composer")).Padding(10, 12).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Row(c).Grow(1).MinWidth(0).Height(34).Radius(6).Clip().Background(pal.searchTint).Border(1, pal.searchBorder).AlignItems(ui.Center).Children(func() {
					in := ui.TextInputBase(c.Key(key+"-input"), spec.Draft).Grow(1).MinWidth(0).
						Padding(0, 8, 0, 10).Placeholder(tl(placeholder)).FontSize(12.5).Label(tl("直播弹幕输入框"))
					if spec.Input != nil {
						in.Bind(spec.Input)
					}
					if in.Submitted() {
						spec.OnSend()
					}
				})
				disabled := spec.Sending || strings.TrimSpace(*spec.Draft) == ""
				sendBtn := ui.ButtonBase(c.Key(key + "-send")).Height(34).PaddingX(14).Radius(6).Center().
					FocusRing(false).Disabled(disabled).Label(tl("发送"))
				if disabled {
					sendBtn.Background(pal.accent.Alpha(0.45))
				} else {
					sendBtn.Background(onOff(sendBtn.Hovered(), pal.accent.Alpha(0.88), pal.accent))
				}
				sendBtn.Children(func() {
					ui.Text(c, tl(onOff(spec.Sending, "…", "发送"))).FontSize(12.5).FontWeight(600).TextColor(white).SingleLine()
				})
				if sendBtn.Clicked() {
					spec.OnSend()
				}
			})
		case spec.ReadOnlyHint != "":
			ui.Box(c).Height(1).Background(pal.hairline)
			ui.Row(c.Key(key + "-readonly")).Height(42).PaddingX(14).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tl(spec.ReadOnlyHint)).FontSize(12).TextColor(pal.faint).SingleLine().Shrink(1).MinWidth(0)
				if spec.ReadOnlyAction != nil {
					ui.Spacer(c)
					if ui.Button(c.Key(key+"-readonly-act"), tl(spec.ReadOnlyActionLabel)).Clicked() {
						spec.ReadOnlyAction()
					}
				}
			})
		}
	})
}

func liveChatRow(c *ui.Context, m liveChatItem) {
	kind := m.Kind
	body := m.Text
	if kind == liveChatMessage && strings.HasPrefix(body, "[SC]") {
		kind = liveChatSuperChat
		if trimmed := strings.TrimSpace(strings.TrimPrefix(body, "[SC]")); trimmed != "" {
			body = trimmed
		}
	}
	ui.Box(c).Padding(4, 14).Children(func() {
		switch kind {
		case liveChatSuperChat:
			scColor := ui.Hex("#ffb020")
			tag := "[SC]"
			switch {
			case m.Price > 0:
				tag = "SC " + livepkg.FormatSuperChatPrice(m.Price)
			case m.Badge != "":
				tag = m.Badge
			}
			ui.Column(c).Padding(8, 10).Gap(3).Radius(8).Background(scColor.Alpha(0.18)).Border(1, scColor.Alpha(0.5)).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tl(m.User)).FontSize(12).FontWeight(700).TextColor(pal.strong).SingleLine().Grow(1)
					ui.Text(c, tl(tag)).FontSize(11).FontWeight(700).TextColor(scColor).SingleLine()
				})
				ui.Text(c, tl(body)).FontSize(12.5).TextColor(pal.text).MaxLines(4)
			})
		case liveChatGift:
			notice := body
			if notice == "" {
				notice = fmt.Sprintf("%s 投喂了 %s ×%d", m.User, m.GiftName, max(1, m.GiftNum))
			}
			ui.Row(c).Padding(5, 8).Radius(6).Background(pal.accent.Alpha(0.12)).Children(func() {
				ui.Text(c, tl(notice)).FontSize(12).FontWeight(600).TextColor(pal.accent).MaxLines(2)
			})
		case liveChatNotice:
			ui.Text(c, tl(strings.TrimSpace(m.User+" "+body))).FontSize(11.5).TextColor(pal.faint).MaxLines(2)
		default:
			textColor := normalizeDanmakuColor(m.Color)
			userColor := normalizeDanmakuColor(m.UserColor)
			if m.Badge == "" && userColor == 0 && textColor == 0 {
				line := body
				if m.User != "" {
					line = m.User + "：" + body
				}
				ui.Text(c, tl(line)).FontSize(12.5).TextColor(pal.text).MaxLines(4)
				return
			}
			spans := make([]ui.Span, 0, 4)
			var label strings.Builder
			if m.Badge != "" {
				bc := liveChatRGB(m.BadgeColor, pal.accent)
				badgeTxt := tl(m.Badge)
				spans = append(spans,
					ui.Span{
						Text:       badgeTxt,
						Size:       11,
						Weight:     700,
						Color:      bc,
						Background: bc.Alpha(0.16),
						Radius:     4,
						PaddingX:   4,
						PaddingY:   1,
					},
					ui.Span{Text: " "},
				)
				label.WriteString(badgeTxt)
				label.WriteByte(' ')
			}
			if m.User != "" {
				userTxt := tl(m.User + "：")
				spans = append(spans, ui.Span{
					Text:   userTxt,
					Weight: onOff(userColor != 0, 600, 500),
					Color:  liveChatRGB(userColor, pal.text),
				})
				label.WriteString(userTxt)
			}
			bodyTxt := tl(body)
			spans = append(spans, ui.Span{
				Text:  bodyTxt,
				Color: liveChatRGB(textColor, pal.text),
			})
			label.WriteString(bodyTxt)
			ui.RichText(c, spans...).FontSize(12.5).TextColor(pal.text).MaxLines(4).Label(tl(label.String()))
		}
	})
}
