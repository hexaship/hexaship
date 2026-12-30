package runtimes

import (
	"testing"
	"testing/fstest"

	"github.com/hexaship/hexaship/internal/core"
)

func TestParse(t *testing.T) {
	for _, c := range []struct {
		in      string
		yes, no []string
	}{
		{"24", []string{"24.0.0", "24.9.9"}, []string{"22.23.3", "25.0.0"}},
		{"v24.1.0", []string{"24.1.0"}, []string{"24.1.1", "24.0.0"}},
		{"24.x", []string{"24.5.0"}, []string{"25.0.0"}},
		{"22.11.x", []string{"22.11.9"}, []string{"22.12.0"}},
		{">=18", []string{"18.0.0", "26.0.0"}, []string{"17.9.9"}},
		{">= 22.12.0", []string{"22.12.0"}, []string{"22.11.0"}},
		{">20", []string{"21.0.0"}, []string{"20.9.0"}},
		{"<=20", []string{"20.9.0"}, []string{"21.0.0"}},
		{"^22.12", []string{"22.23.3"}, []string{"22.11.0", "23.0.0"}},
		{"^0.2.3", []string{"0.2.9"}, []string{"0.3.0"}},
		{"~22.1", []string{"22.1.5"}, []string{"22.2.0"}},
		{"~22", []string{"22.9.0"}, []string{"23.0.0"}},
		{">=18 <23", []string{"22.23.3"}, []string{"23.0.0", "17.0.0"}},
		{"18 - 20", []string{"20.5.0"}, []string{"21.0.0"}},
		{"^20.19.0 || >=22.12.0", []string{"20.19.0", "24.0.0"}, []string{"21.0.0", "22.11.0"}},
		{"*", []string{"1.0.0"}, nil},
		{"lts/*", []string{"24.1.0"}, []string{"22.23.3"}},
		{"lts/jod", []string{"22.23.3"}, []string{"24.0.0"}},
		{"node", []string{"22.23.3"}, nil},
	} {
		w, ok := parse(c.in)
		if !ok {
			t.Errorf("%q was not read", c.in)
			continue
		}
		for _, v := range c.yes {
			if at, _ := exact(v); !w.has(at) {
				t.Errorf("%q should allow %s", c.in, v)
			}
		}
		for _, v := range c.no {
			if at, _ := exact(v); w.has(at) {
				t.Errorf("%q should not allow %s", c.in, v)
			}
		}
	}
	for _, bad := range []string{"", "iojs", "lts/unknown", "24.0.0-nightly", ">=", "18 ||", "git://x", "system", "^"} {
		if _, ok := parse(bad); ok {
			t.Errorf("%q was read", bad)
		}
	}
}

func TestReadNode(t *testing.T) {
	file := func(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }
	engines := file(`{"engines":{"node":">=24"}}`)
	for _, c := range []struct {
		files fstest.MapFS
		want  core.NodeWant
	}{
		{fstest.MapFS{}, core.NodeWant{}},
		{fstest.MapFS{".nvmrc": file("# pinned\nv24 # for now\n"), ".node-version": file("20"), "package.json": engines}, core.NodeWant{Version: "v24", From: ".nvmrc"}},
		{fstest.MapFS{".nvmrc": file("\n"), ".node-version": file("20.1.0\r\n"), "package.json": engines}, core.NodeWant{Version: "20.1.0", From: ".node-version"}},
		{fstest.MapFS{"package.json": engines}, core.NodeWant{Version: ">=24", From: "package.json engines.node"}},
		{fstest.MapFS{"package.json": file("not json")}, core.NodeWant{}},
	} {
		if got := ReadNode(c.files); got != c.want {
			t.Errorf("%v: got %+v, want %+v", c.files, got, c.want)
		}
	}
}
