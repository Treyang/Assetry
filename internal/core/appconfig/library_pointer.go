package appconfig

import "time"

const libraryPointerVersion = 1

type libraryPointerFile struct {
	Version  int    `json:"version"`
	RootPath string `json:"root_path"`
	SavedAt  int64  `json:"saved_at"`
}

func DefaultLibraryPointerPath() (string, error) { return defaultAppConfigPath("last-library.json") }
func LoadLibraryPointer(path string) (string, bool, error) {
	return loadPointer(path, "上次资产库指针", "root_path", libraryPointerVersion)
}
func SaveLibraryPointer(path, root string, now time.Time) error {
	return savePointer(path, root, "上次资产库指针", "root_path", libraryPointerVersion, now)
}
