package sandbox

import (
	"fmt"
	"regexp"
	"strings"
)

var envNameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ParseEnv 按 docker --env-file 规则解析环境变量 (逐行 NAME=value, 跳过空行与 # 注释, 同名后写覆盖), 返回首个格式错误.
func ParseEnv(text string) (vars, names []string, err error) {
	values := map[string]string{}
	for i, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		name, value, ok := strings.Cut(strings.TrimLeft(line, " \t"), "=")
		if !ok || !envNameRE.MatchString(name) {
			if err == nil {
				err = fmt.Errorf("line %d is not NAME=value", i+1)
			}
			continue
		}
		if _, seen := values[name]; !seen {
			names = append(names, name)
		}
		values[name] = value
	}
	for _, n := range names {
		vars = append(vars, n+"="+values[n])
	}
	return vars, names, err
}
