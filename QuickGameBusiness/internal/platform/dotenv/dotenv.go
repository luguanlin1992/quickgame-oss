// Package dotenv 为示例的命令行入口加载本机环境配置。
package dotenv

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

// Load 将指定文件中的配置加载到进程环境变量。
// 已存在的环境变量优先，便于临时覆盖 .env 配置。
// 文件不存在时不报错，方便生产环境通过真正的环境变量启动。
func Load(path string) error {
	return loadDotEnv(path, nil, false)
}

// LoadScene 先加载公共配置再加载实例配置；原始进程环境始终具有最高优先级。
func LoadScene(commonPath, instancePath string) error {
	original := make(map[string]bool)
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		original[key] = true
	}
	if err := loadDotEnv(commonPath, nil, false); err != nil {
		return err
	}
	return loadDotEnv(instancePath, original, true)
}

func loadDotEnv(path string, protected map[string]bool, required bool) error {
	file, err := os.Open(path)
	if os.IsNotExist(err) {
		if required {
			return fmt.Errorf("scene instance config %q does not exist", path)
		}
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	line := 0
	for scanner.Scan() {
		line++
		value := strings.TrimSpace(scanner.Text())
		if value == "" || strings.HasPrefix(value, "#") {
			continue
		}
		key, raw, ok := strings.Cut(value, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			return fmt.Errorf("invalid .env entry at line %d", line)
		}
		raw = strings.TrimSpace(raw)
		if len(raw) >= 2 && ((raw[0] == '"' && raw[len(raw)-1] == '"') || (raw[0] == '\'' && raw[len(raw)-1] == '\'')) {
			raw = raw[1 : len(raw)-1]
		}
		_, exists := os.LookupEnv(key)
		if !exists || protected != nil && !protected[key] {
			if err := os.Setenv(key, raw); err != nil {
				return fmt.Errorf("set %s from .env: %w", key, err)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return nil
}
