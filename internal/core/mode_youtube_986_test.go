package core

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// ytJSFake serves one player script.
type ytJSFake struct {
	fakeYT
	js string
}

func (f *ytJSFake) FetchText(context.Context, string) (string, error) { return f.js, nil }

// ytSeededPlayer has player 32ecd6ef's shape (player_es6_tcl, 2026-12): the
// URL builder Bl looks its strings up through e=g.D[15]%28662, and its caller
// seeds g.D[15] on the line above the call. Unseeded, a[g.d[NaN]] throws.
const ytSeededPlayer = `var _yt_player={};(function(g){var window=this;
g.d=[];g.d[112]="set";g.d[1959]="alr";g.d[1175]="yes";g.D=[];
g.Lj=function(a){this.q={u:a}};
g.Lj.prototype.Xn=function(){if(this.q.alr!=="yes")throw Error("alr");this.q.n=this.q.n.split("").reverse().join("")};
g.Lj.prototype.set=function(k,v){this.q[k]=v};
g.Lj.prototype.get=function(k){return this.q[k]};
Bl=function(a,b=g.d[81],c=g.d[81]){var e=g.D[15]%28662;g.D[2]=e^30234916;a=new g.Lj(a,!0);a[g.d[e^4347]](g.d[e^5932],g.d[e^5148]);return a};
function Mj(){var a=this.Ka;g.D[15]=12730163;
b=Bl("");g.D[14]=7114309}
})(_yt_player);`

func ytSolveN(t *testing.T, js, n string) (string, error) {
	t.Helper()
	w := &ytLocalSigner{e: &env{}, svc: &ytJSFake{js: js}}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	return w.solveNLocked(ctx, "https://www.youtube.com/s/player/32ecd6ef/player_es6_tcl.vflset/en_US/base.js", n)
}

func TestYTSignerSolvesNSeededOnTheLineAbove(t *testing.T) {
	t.Parallel()
	got, err := ytSolveN(t, ytSeededPlayer, "abcdef")
	if err != nil || got != "fedcba" {
		t.Fatalf("solveN = %q, %v; want fedcba", got, err)
	}
}

// YT_PLAYER_JS lists base.js files (comma-separated) to solve n with, as
// downloaded from https://www.youtube.com/s/player/<id>/<variant>/base.js.
func TestYTSignerSolvesNOnRealPlayers(t *testing.T) {
	paths := os.Getenv("YT_PLAYER_JS")
	if paths == "" {
		t.Skip("set YT_PLAYER_JS to real base.js paths")
	}
	for _, p := range strings.Split(paths, ",") {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		const n = "Qx3kTJ0wS1Wz9_vA"
		got, err := ytSolveN(t, string(b), n)
		if err != nil || got == "" || got == n {
			t.Errorf("%s: solveN(%q) = %q, %v", p, n, got, err)
			continue
		}
		t.Logf("%s: n %s -> %s", p, n, got)
	}
}
