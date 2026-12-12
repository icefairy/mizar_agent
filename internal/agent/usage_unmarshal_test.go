package agent

import (
	"encoding/json"
	"testing"
)

// 上游 usage 里的「缓存命中 token 数」字段名五花八门，而 Usage.CachedTokens 只认
// 顶层 cached_tokens。璇玑网关（以及它背后多数上游）实际把命中数放在
// prompt_cache_hit_tokens 或 prompt_tokens_details.cached_tokens，顶层
// cached_tokens 恒为 0 —— 结果 mizar 侧日志/TUI/未命中提示全部看不到命中。
//
// 这组用例锁住三条兜底路径，顺序是「顶层 cached_tokens > prompt_cache_hit_tokens
// > prompt_tokens_details.cached_tokens」，任一命中即可。
func TestUsageUnmarshalCachedTokens(t *testing.T) {
	cases := []struct {
		name string
		json string
		want int
	}{
		{
			name: "顶层 cached_tokens（标准 OpenAI）",
			json: `{"prompt_tokens":100,"completion_tokens":42,"total_tokens":142,"cached_tokens":60}`,
			want: 60,
		},
		{
			name: "prompt_cache_hit_tokens（deepseek/璇玑实际形态）",
			json: `{"prompt_tokens":1830,"completion_tokens":8,"total_tokens":1838,"cached_tokens":0,"prompt_cache_hit_tokens":1664,"prompt_cache_miss_tokens":166}`,
			want: 1664,
		},
		{
			name: "prompt_tokens_details.cached_tokens（OpenAI 嵌套标准）",
			json: `{"prompt_tokens":1830,"completion_tokens":8,"total_tokens":1838,"prompt_tokens_details":{"cached_tokens":1664,"audio_tokens":0}}`,
			want: 1664,
		},
		{
			name: "顶层与嵌套同时存在且一致",
			json: `{"prompt_tokens":1830,"prompt_cache_hit_tokens":1664,"prompt_tokens_details":{"cached_tokens":1664}}`,
			want: 1664,
		},
		{
			name: "全无缓存字段（未命中）",
			json: `{"prompt_tokens":1828,"completion_tokens":8,"total_tokens":1836}`,
			want: 0,
		},
		{
			name: "prompt_tokens_details 为 null（部分上游）",
			json: `{"prompt_tokens":100,"prompt_tokens_details":null,"prompt_cache_hit_tokens":80}`,
			want: 80,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var u Usage
			if err := json.Unmarshal([]byte(c.json), &u); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if u.CachedTokens != c.want {
				t.Errorf("CachedTokens = %d, want %d (json=%s)", u.CachedTokens, c.want, c.json)
			}
		})
	}
}

// 其余字段不能被兜底逻辑弄丢（自定义 UnmarshalJSON 最容易踩的坑：
// 只挑了自己关心的字段，别的字段全归零）。
func TestUsageUnmarshalKeepsOtherFields(t *testing.T) {
	var u Usage
	raw := `{"prompt_tokens":1830,"completion_tokens":8,"total_tokens":1838,"prompt_cache_hit_tokens":1664}`
	if err := json.Unmarshal([]byte(raw), &u); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if u.PromptTokens != 1830 || u.CompletionTokens != 8 || u.TotalTokens != 1838 {
		t.Errorf("其他字段丢失: %+v", u)
	}
}

// 序列化仍走原 tag（cached_tokens），保证既有消费方（前端/日志）不受影响。
func TestUsageMarshalRoundTrip(t *testing.T) {
	u := Usage{PromptTokens: 100, CompletionTokens: 42, TotalTokens: 142, CachedTokens: 60}
	b, err := json.Marshal(u)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back Usage
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if back != u {
		t.Errorf("round trip = %+v, want %+v", back, u)
	}
}
