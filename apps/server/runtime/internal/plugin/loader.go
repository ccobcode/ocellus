package plugin

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

func CloseAll(plugins []*Sidecar) {
	var wg sync.WaitGroup
	for _, p := range plugins {
		wg.Go(p.Close)
	}
	wg.Wait()
}

const (
	// InstallDir 存放上传安装的插件目录 (<id>/).
	InstallDir = "plugins"
	// DataDir 存放插件私有数据目录 (plugin-data/<id>/), 经 OCELLUS_PLUGIN_DATA_ROOT 传入.
	DataDir = "plugin-data"
	// SkillsDir 暂存插件 Skill (plugin-skills/<id>/skills/), 供运行时加载并只读挂载进沙箱 (插件源目录未必在 Docker 可挂载路径下).
	SkillsDir = "plugin-skills"
)

// EnsureDirs 创建运行时目录下的插件安装, 数据与 Skill 暂存目录.
func EnsureDirs(home string) (installRoot, dataRoot, skillsRoot string, err error) {
	installRoot, dataRoot, skillsRoot = filepath.Join(home, InstallDir), filepath.Join(home, DataDir), filepath.Join(home, SkillsDir)
	for _, dir := range []string{installRoot, dataRoot, skillsRoot} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", "", "", fmt.Errorf("initialize the runtime directory %s: %w", dir, err)
		}
	}
	return installRoot, dataRoot, skillsRoot, nil
}
