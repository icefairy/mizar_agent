package agent

// Clone 复制一个 Agent 实例，用于多会话并发。
//
// 语义：**共享只读/全局服务，隔离运行态**。
//
//   - 共享（直接复用指针）：LLM、Plugins（工具注册表）、System/Soul/SkillsPrompt
//     等提示词素材、Compactor、Tuner、Guard、Jobs、PlanMode、GrillMode、
//     GoalService、SubAgents、BgReview、AuxLLM、Hooks 等。
//     这些都是进程级服务，复制一份会让两边注册表/计数器不一致。
//   - 隔离（重新分配）：Initial（会话历史）、OnLLMStream / OnToolExchange /
//     OnCompact（闭包捕获会话 id）、StatsData、steer 槽位、aborted、
//     runActive、runCancel、currentTask、cacheStats。
//
// 典型用途：Web UI 多会话同时运行 —— 每个会话一个 Clone，
// 事件各自带 conversation_id，互不串台。
func (a *Agent) Clone() *Agent {
	if a == nil {
		return nil
	}
	n := &Agent{
		// ---- 共享的进程级服务 ----
		LLM:            a.LLM,
		Plugins:        a.Plugins,
		System:         a.System,
		Soul:           a.Soul,
		SkillsPrompt:   a.SkillsPrompt,
		RepoMapPrompt:  a.RepoMapPrompt, // 仓库地图摘要随工作目录，克隆时继承
		MemoryPrompt:   a.MemoryPrompt,
		ContextAllow:   a.ContextAllow,   // P-5 项目信任放行判定（进程级策略）
		TodoInject:     a.TodoInject,     // H-2 压缩后待办重注入（共用同一回调）
		toolInjectMode: a.toolInjectMode, // 注入模式进程级策略；toolIndex（已加载集合）每会话独立，留空
		ToolUses:       a.ToolUses,       // 使用统计快照（进程级只读回调）：子代理同样隐藏 0 次使用的长尾工具
		PluginDir:      a.PluginDir,
		WorkDir:        a.WorkDir,
		MaxSteps:       a.MaxSteps,
		VerboseLog:     a.VerboseLog,
		Compactor:      a.Compactor,
		Hooks:          a.Hooks,
		Tuner:          a.Tuner,
		Guard:          a.Guard,
		Permission:     a.Permission, // 权限门禁进程级共享：模式切换对全部会话/子代理即时生效（GAP-S2）
		Jobs:           a.Jobs,
		PlanMode:       a.PlanMode,
		GrillMode:      a.GrillMode,
		GoalService:    a.GoalService,
		GoalLoop:       a.GoalLoop,
		SubAgents:      a.SubAgents,
		BgReview:       a.BgReview,
		Completeness:   a.Completeness,
		AuxLLM:         a.AuxLLM,
		AskUser:        a.AskUser,

		RunMetrics:    a.RunMetrics, // 行为指标回调：进程级只读，子会话同样上报
		MetricsSource: a.MetricsSource,

		// —— 进程级只读回调/决策器（2026-12-30 审计修复）——
		// 之前漏了这四项，WebUI/网关的每会话克隆实例拿不到它们：
		//   - SkillRelevant：按任务相关性注入技能段永不触发（技能「在 WebUI 没体现」的根因）
		//   - Policy / PolicyTelemetry / PolicyMetrics：~/.mizar/policies/*.ts 策略层与遥测在 WebUI 会话失效
		// 四者都是进程级单例（main.go 里一次装配），按 clone.go 顶部约定应当共享。
		SkillRelevant:   a.SkillRelevant,
		Policy:          a.Policy,
		PolicyTelemetry: a.PolicyTelemetry,
		PolicyMetrics:   a.PolicyMetrics,

		// 技能/记忆提示段的共享盒子（母体与克隆共用同一份指针）：
		// 否则母体重载技能后，已存在的会话克隆仍持旧串（见 shared_prompt.go）。
		skillsBox: a.skillsBox,
		memBox:    a.memBox,

		// ---- 运行态：全新，不继承父实例 ----
		Initial: nil,
		// ConvID 由调用方（server.agentPool）在克隆后立即赋值；
		// 这里显式清空，避免从模板继承一个错误的会话归属。
		ConvID:           "",
		StatsData:        &StatsDataRef{},
		callParser:       a.callParser,
		Commands:         a.Commands, // 斜杠命令注册表只读，共享
		cacheStats:       &CacheStats{},
		steer:            nil,
		steerSeq:         0,
		currentTask:      "",
		OnLLMStream:      nil,
		OnToolExchange:   nil,
		OnCompact:        nil,
		OnCompactStart:   nil,
		OnCompactBackoff: nil,
		OnEmergencyTrim:  nil,
	}
	// aborted / runActive / runCancel 是零值语义（未中止、未运行、无取消函数），
	// 新实例保持零值即可，不能从父实例复制。
	return n
}
