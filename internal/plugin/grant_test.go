package plugin

import (
	"path/filepath"
	"testing"
	"time"
)

func TestGrantRoundTripAndCovers(t *testing.T) {
	hub := t.TempDir()
	path := GrantPath(hub, "dev.test.hello")
	g, err := LoadGrant(path)
	if err != nil {
		t.Fatal(err)
	}
	if g.Enabled {
		t.Fatal("无文件时应默认停用")
	}
	g.Enabled = true
	g.GrantedVersion = "1.0.0"
	g.GrantedPermissions = []Permission{PermKVOwn, PermAssetsRead}
	if err := SaveGrant(path, g, time.Now()); err != nil {
		t.Fatal(err)
	}
	g2, err := LoadGrant(path)
	if err != nil {
		t.Fatal(err)
	}
	if !g2.Enabled || !g2.Covers([]Permission{PermKVOwn}) || g2.Covers([]Permission{PermAssetsWrite}) {
		t.Fatalf("授权快照往返异常: %+v", g2)
	}
	if filepath.Base(path) != "grant.json" {
		t.Fatal("grant.json 路径异常")
	}
}

func TestOwnedStore(t *testing.T) {
	hub := t.TempDir()
	path := OwnedPath(hub, "dev.test.hello")
	s, err := OpenOwned(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Contains("uid-1") {
		t.Fatal("初始应为空")
	}
	if err := s.Add("uid-1"); err != nil {
		t.Fatal(err)
	}
	if err := s.Add("uid-1"); err != nil {
		t.Fatal(err)
	}
	s2, err := OpenOwned(path)
	if err != nil {
		t.Fatal(err)
	}
	if !s2.Contains("uid-1") || s2.Contains("uid-2") {
		t.Fatal("owned 往返异常")
	}
	if got := s2.List(); len(got) != 1 || got[0] != "uid-1" {
		t.Fatalf("owned List 异常: %v", got)
	}
}

func TestMountViewBindings(t *testing.T) {
	hub := t.TempDir()
	path := BindingsPath(hub)
	if filepath.Base(path) != "plugin-bindings.json" {
		t.Fatal("绑定文件路径异常")
	}
	b, err := OpenMountViewBindings(path)
	if err != nil {
		t.Fatal(err)
	}
	if b.Get("mount-1") != "" {
		t.Fatal("初始应无绑定")
	}
	if err := b.Set("mount-1", "dev.test.hello/gallery"); err != nil {
		t.Fatal(err)
	}
	b2, err := OpenMountViewBindings(path)
	if err != nil {
		t.Fatal(err)
	}
	if b2.Get("mount-1") != "dev.test.hello/gallery" {
		t.Fatalf("绑定往返异常: %q", b2.Get("mount-1"))
	}
	if err := b2.Set("mount-1", ""); err != nil {
		t.Fatal(err)
	}
	if b2.Get("mount-1") != "" {
		t.Fatal("解绑后应为空")
	}
}
