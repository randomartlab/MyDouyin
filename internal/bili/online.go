package bili

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
)

// OnlineTotal is how many watch part cid of bvid right now, worded as the
// play page's 「N 人正在看」 has it ("38", "1.2万+"), from
// /x/player/online/total; "" where Bilibili hides it. A Bangumi episode asks
// by its own bvid and cid: ep_id alone is refused (-400). /x/player/wbi/v2's
// online_count is not used, as it says 1 to anyone not signed in.
func (c *Client) OnlineTotal(ctx context.Context, bvid string, cid int64) (string, error) {
	bvid = strings.TrimSpace(bvid)
	if bvid == "" || cid <= 0 {
		return "", nil
	}
	params := map[string]string{"bvid": bvid, "cid": strconv.FormatInt(cid, 10)}
	data, _, err := c.getAPI(ctx, "/x/player/online/total", params, false, "https://www.bilibili.com/video/"+bvid+"/")
	if err != nil {
		return "", err
	}
	var payload struct {
		Total      string `json:"total"`
		ShowSwitch struct {
			Total bool `json:"total"`
		} `json:"show_switch"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return "", err
	}
	if !payload.ShowSwitch.Total {
		return "", nil
	}
	return strings.TrimSpace(payload.Total), nil
}
