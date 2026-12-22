// 策略持久化 KV（~/.mizar/policies/state.json）：让策略跨轮记住「上次注入时间 /
// 命中率基线」等小状态，不依赖 VM 内存（热重载后仍保留）。
package policy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	"mizar/internal/config"
)

const maxPolicyStateBytes = 64 * 1024 // 策略状态文件上限，防策略脚本写爆磁盘

// PolicyState 线程安全的策略状态读写器。
type PolicyState struct {
	mu    sync.Mutex
	path  string
	scope string // 策略名隔离前缀（空=无前缀）
}

func (s *PolicyState) key(k string) string {
	if s.scope != "" {
		return s.scope + ":" + k
	}
	return k
}

// policyStatePathOverride 仅用于测试隔离（空=用默认 ~/.mizar/policies/state.json）。
var policyStatePathOverride string

func NewPolicyState(path string) *PolicyState {
	return newPolicyStateWithKey(path, "")
}

// newPolicyStateWithKey 带策略名前缀隔离的构造器（策略宿主函数用）。
func newPolicyStateWithKey(path, scope string) *PolicyState {
	if path == "" {
		path = policyStatePathOverride
	}
	if path == "" {
		path = filepath.Join(config.ConfigDir(), "policies", "state.json")
	}
	return &PolicyState{path: path, scope: scope}
}

func (s *PolicyState) load() map[string]string {
	b, err := os.ReadFile(s.path)
	if err != nil {
		return map[string]string{}
	}
	if len(b) > maxPolicyStateBytes {
		return map[string]string{}
	}
	var m map[string]string
	if json.Unmarshal(b, &m) != nil || m == nil {
		return map[string]string{}
	}
	return m
}

func (s *PolicyState) save(m map[string]string) {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil || len(b) > maxPolicyStateBytes {
		return
	}
	_ = os.MkdirAll(filepath.Dir(s.path), 0755)
	_ = os.WriteFile(s.path, append(b, '\n'), 0644)
}

// Get 读取一个键（不存在返回 ""）。
func (s *PolicyState) Get(key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.load()[s.key(key)]
}

// Set 写入一个键；value 为空表示删除该键。返回是否成功。
func (s *PolicyState) Set(key, value string) bool {
	if key == "" || len(key) > 256 || len(value) > 4096 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.load()
	k := s.key(key)
	if value == "" {
		delete(m, k)
	} else {
		m[k] = value
	}
	s.save(m)
	return true
}

// Path 返回状态文件路径。
func (s *PolicyState) Path() string { return s.path }
