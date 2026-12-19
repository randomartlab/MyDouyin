package yt

import (
	"strings"
	"testing"
)

func TestFindPlayerSigner(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, code string
		want       PlayerSigner
	}{{
		name: "plain",
		code: `var _yt_player={};(function(g){var window=this;function helper(x){return x}
Kza=function(a,b="",c=""){a=new g.Kz(a,!0);a.set("alr","yes");return a};function other(){return 1}})(_yt_player);`,
		want: PlayerSigner{Name: "Kza"},
	}, {
		name: "seed before the call",
		code: `g.B=[];
z6a=function(a,b="",c=""){a.B?1:0};
Vr=function(a,b=g.d[12],c=g.d[12]){var e=g.B[55]%18215;g.B[e^3330]=e^11157728;a=new g.nk(a,!0);a[g.d[e^3484]](g.d[e^3752],g.d[e^1301]);return a};
foo(){g.B[54]=1;g.B[55]=513383;b=Vr("");g.B[54]=6790049}`,
		want: PlayerSigner{Name: "Vr", Setup: "g.B[55]=513383;"},
	}, {
		// player 32ecd6ef (player_es6_tcl, 2026-12) seeds its slot a line above the call.
		name: "seed on the line above the call",
		code: `Bl=function(a,b=g.d[81],c=g.d[81]){var e=g.D[15]%28662;g.D[2]=e^30234916;a=new g.Lj(a,!0);a[g.d[e^4347]](g.d[e^5932],g.d[e^5148]);return a};
let U=Bl(B||c[g.d[p^5982]]||g.d[p^5398],P,H);
a=this.Ka;g.D[15]=12730163;
b=Bl("");g.D[14]=7114309;f=zl(f,null)`,
		want: PlayerSigner{Name: "Bl", Setup: "g.D[15]=12730163;"},
	}, {
		name: "defaults before the slot",
		code: `JP=function(a,b,c){b=b===void 0?"":b;var e=g.B[3]%99;a=new g.qL(a,!0);return a};
g.B[3]=42;b=JP("")`,
		want: PlayerSigner{Name: "JP", Setup: "g.B[3]=42;"},
	}} {
		got, err := FindPlayerSigner(tc.code)
		if err != nil || got != tc.want {
			t.Errorf("%s: FindPlayerSigner = %+v, %v; want %+v", tc.name, got, err, tc.want)
		}
	}
}

func TestFindPlayerSignerNamesMissingSeed(t *testing.T) {
	t.Parallel()
	code := `Bl=function(a,b,c){var e=g.D[15]%28662;a=new g.Lj(a,!0);return a};b=Bl("")`
	_, err := FindPlayerSigner(code)
	if err == nil || !strings.Contains(err.Error(), "Bl 的密钥 g.D[15]") {
		t.Fatalf("FindPlayerSigner without a seed = %v; want the missing key named", err)
	}
	if _, err := FindPlayerSigner(`var x=1;`); err == nil {
		t.Fatal("FindPlayerSigner found a signer in a script without one")
	}
}

func TestUnwrapPlayerIIFE(t *testing.T) {
	t.Parallel()
	body, err := UnwrapPlayerIIFE(`var _yt_player={};(function(g){var window=this;Kza=function(a,b="",c=""){a=new g.Kz(a,!0);a.set("alr","yes");return a}})(_yt_player);`)
	if err != nil {
		t.Fatalf("UnwrapPlayerIIFE error: %v", err)
	}
	if strings.HasPrefix(body, "var window=this;") {
		t.Fatalf("expected var window=this; stripped, got %q", body)
	}
	if !strings.Contains(body, `a.set("alr","yes")`) {
		t.Fatalf("unwrapped body missing signer: %q", body)
	}
	if _, err := UnwrapPlayerIIFE("var x=1;"); err == nil {
		t.Fatal("UnwrapPlayerIIFE accepted a script without the player IIFE")
	}
}
