package douyu

import (
	"testing"
	"time"
)

func TestDecodeDouyuSuperChatCommAndVoiceTrlt(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)

	// Nested comm_chatmsg (1-level STT escaping inside chatmsg: @A= -> @=, @S -> /)
	commBody := "type@=comm_chatmsg/cid@=c100/cprice@=3000/cet@=90/now@=1700000000/chatmsg@=nn@A=斗鱼大佬@Stxt@A=这波稳了@S/"
	msgs := decodeSTTFramesAt(EncodeSTT(commBody), now)
	if len(msgs) != 1 {
		t.Fatalf("expected 1 comm_chatmsg SC, got %d", len(msgs))
	}
	if !msgs[0].SuperChat || msgs[0].ID != "douyu:c100" || msgs[0].User != "斗鱼大佬" || msgs[0].PriceCNY != 30 || msgs[0].DurationSec != 90 {
		t.Fatalf("unexpected comm_chatmsg SC: %+v", msgs[0])
	}

	// voice_trlt with double-escaped STT array (multiple items + decimal price; elements delimited by @S inside list)
	vtBody := "type@=voice_trlt/list@=id@AA=v200@ASun@AA=语音哥@AScontent@AA=语音醒目留言@ASrealPrice@AA=5000@ASacptime@AA=1700000000@ASetime@AA=1700000120@AS@Sid@AA=v201@ASun@AA=小数哥@AScontent@AA=第二条@ASrealPrice@AA=1990@ASacptime@AA=1700000001@ASetime@AA=1700000061@AS/"
	vtMsgs := decodeSTTFramesAt(EncodeSTT(vtBody), now)
	if len(vtMsgs) != 2 {
		t.Fatalf("expected 2 voice_trlt SCs, got %d", len(vtMsgs))
	}
	if !vtMsgs[0].SuperChat || vtMsgs[0].ID != "douyu:vt:v200" || vtMsgs[0].User != "语音哥" || vtMsgs[0].PriceCNY != 50 || vtMsgs[0].DurationSec != 120 {
		t.Fatalf("unexpected voice_trlt SC[0]: %+v", vtMsgs[0])
	}
	if !vtMsgs[1].SuperChat || vtMsgs[1].ID != "douyu:vt:v201" || vtMsgs[1].PriceCNY != 19.9 || vtMsgs[1].DurationSec != 60 {
		t.Fatalf("unexpected voice_trlt SC[1]: %+v", vtMsgs[1])
	}

	// Single-level voice_trlt whose content contains escaped slash ("@AS" -> "@S" after outer decode)
	singleBody := "type@=voice_trlt/list@=id@A=v300@Sun@A=单层哥@Scontent@A=A@ASB@SrealPrice@A=3000@Sacptime@A=1700000000@Setime@A=1700000060@S/"
	singleMsgs := decodeSTTFramesAt(EncodeSTT(singleBody), now)
	if len(singleMsgs) != 1 || singleMsgs[0].ID != "douyu:vt:v300" || singleMsgs[0].Text != "[SC] A/B" {
		t.Fatalf("unexpected single-level voice_trlt SC: %+v", singleMsgs)
	}
}
