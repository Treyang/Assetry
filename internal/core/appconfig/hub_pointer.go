package appconfig

import "time"

const hubPointerVersion = 1

func DefaultHubPointerPath() (string, error) { return defaultAppConfigPath("hub-dir.json") }
func LoadHubPointer(path string) (string, bool, error) {
	return loadPointer(path, "数据目录指针", "data_dir", hubPointerVersion)
}
func SaveHubPointer(path, dir string, now time.Time) error {
	return savePointer(path, dir, "数据目录指针", "data_dir", hubPointerVersion, now)
}
