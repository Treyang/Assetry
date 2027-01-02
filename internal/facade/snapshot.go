package facade

import (
	"assetry/internal/core"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type displayFile struct {
	loc     libfs.LibraryLocation
	version model.AssetVersion
	name    string
	kind    model.AssetKind
}

func displaySource(st *core.LibraryStore, id string) (displayFile, error) {
	item, ok := findItem(st, id)
	if !ok || st.CurrentLocation == nil || item.AssetTier != model.AssetTierAsset || st.IsCollectionBoundItem(item) || st.IsScreenshotItem(item) {
		return displayFile{}, errors.New("这份资产已不在树上，请重新选择")
	}
	v, err := st.ResolveAssetVersion(item.UID, 0)
	if err != nil {
		return displayFile{}, err
	}
	ext := v.Ext
	if ext != "" && (!strings.HasPrefix(ext, ".") || filepath.Ext("x"+ext) != ext || libfs.ValidateMountEntryName("x"+ext) != nil) {
		return displayFile{}, errors.New("快照扩展名无效")
	}
	base := strings.TrimSuffix(filepath.Base(item.RelativePath), filepath.Ext(item.RelativePath))
	when(libfs.ValidateMountEntryName(base) != nil || len(base) > 190, func() { base = "资产" })
	return displayFile{*st.CurrentLocation, v, fmt.Sprintf("%s-V%d%s", base, v.VersionNum, ext), item.Kind}, nil
}
func (s *Service) withDisplayFiles(ctx context.Context, ids []string, send func([]string, model.AssetKind) error) (err error) {
	sources, err := callStore(s, ctx, func(st *core.LibraryStore) ([]displayFile, error) {
		out := make([]displayFile, 0, len(ids))
		for _, id := range ids {
			source, e := displaySource(st, id)
			if e != nil {
				return nil, e
			}
			out = append(out, source)
		}
		return out, nil
	})
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "assetry-display-")
	if err != nil {
		return err
	}
	defer func() {
		when(err != nil, func() { err = errors.Join(err, os.RemoveAll(dir)) })
	}()
	paths := make([]string, len(ids))
	for i, src := range sources {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		data, e := libfs.ReadSnapshotBytes(src.loc, src.version.SnapshotSHA)
		if e != nil {
			return fmt.Errorf("无法取用 V%d：%w", src.version.VersionNum, e)
		}
		sub := filepath.Join(dir, fmt.Sprint(i))
		if e = os.Mkdir(sub, 0700); e != nil {
			return e
		}
		paths[i] = filepath.Join(sub, src.name)
		if e = os.WriteFile(paths[i], data, 0600); e != nil {
			return e
		}
	}
	return s.withStore(context.Background(), func(st *core.LibraryStore) error {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		for i, id := range ids {
			now, e := displaySource(st, id)
			if e != nil {
				return e
			}
			if now != sources[i] {
				return errors.New("资产或展示版已变更，请重新取用")
			}
		}
		if e := send(paths, sources[0].kind); e != nil {
			return e
		}
		s.displayDirs = append(s.displayDirs, dir)
		return nil
	})
}
func (s *Service) IsDisplayCopy(path string) bool {
	path = filepath.Clean(path)
	for _, dir := range s.displayDirs {
		if strings.HasPrefix(path, dir+string(filepath.Separator)) {
			return true
		}
	}
	return false
}
func (s *Service) CleanupDisplayFiles() error {
	var errs []error
	for _, dir := range s.displayDirs {
		if err := os.RemoveAll(dir); err != nil {
			errs = append(errs, err)
		}
	}
	s.displayDirs = nil
	return errors.Join(errs...)
}
