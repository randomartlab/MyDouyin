package yt

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// PlayerSigner is base.js's URL builder, X=function(a,b,c){...a=new g.Y(a,!0);
// a.set("alr","yes")...}, which the n solver calls to reach the transform.
// Obfuscated players look its strings up in a table keyed by e=g.B[k]%m, a
// slot each caller seeds with g.B[k]=v shortly before the call.
type PlayerSigner struct {
	Name  string
	Setup string // the statement seeding the slot before each call; "" for a plain player
}

var (
	rePlayerSigner     = regexp.MustCompile(`(?:^|[;,\n])([A-Za-z0-9_$]+)=function\(a,b(?:=[^,(){}]*)?,c(?:=[^,(){}]*)?\)\{([^{}]{0,200}?)\ba=new g\.[A-Za-z0-9_$]+\(a,!0\);`)
	rePlayerSignerSlot = regexp.MustCompile(`\bvar [A-Za-z0-9_$]+=([A-Za-z0-9_$.]+\[\d+\])%\d+;`)
)

// FindPlayerSigner locates the URL builder in base.js and the seed its
// obfuscated string lookups need.
func FindPlayerSigner(code string) (PlayerSigner, error) {
	m := rePlayerSigner.FindStringSubmatch(code)
	if m == nil {
		return PlayerSigner{}, errors.New("未在 base.js 中定位到签名函数")
	}
	s := PlayerSigner{Name: m[1]}
	slot := rePlayerSignerSlot.FindStringSubmatch(m[2])
	if slot == nil {
		return s, nil
	}
	// Players break lines between statements: g.D[15]=12730163;\nb=Bl("").
	call := regexp.MustCompile(`(` + regexp.QuoteMeta(slot[1]) + `=\d+;)\s*[A-Za-z0-9_$]+=` + regexp.QuoteMeta(s.Name) + `\(`)
	c := call.FindStringSubmatch(code)
	if c == nil {
		return PlayerSigner{}, fmt.Errorf("未在 base.js 中找到签名函数 %s 的密钥 %s", s.Name, slot[1])
	}
	s.Setup = c[1]
	return s, nil
}

// UnwrapPlayerIIFE gives the body of base.js's (function(g){...})(_yt_player).
func UnwrapPlayerIIFE(code string) (string, error) {
	i := strings.Index(code, "(function(")
	if i < 0 {
		return "", errors.New("player IIFE not found")
	}
	open := strings.IndexByte(code[i:], '{')
	if open < 0 {
		return "", errors.New("player IIFE open brace not found")
	}
	open += i
	end := strings.LastIndex(code, "})(")
	if end <= open {
		return "", errors.New("player IIFE close not found")
	}
	body := strings.TrimSpace(code[open+1 : end])
	return strings.TrimPrefix(body, "var window=this;"), nil
}
