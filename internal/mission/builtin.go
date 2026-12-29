package mission

import "github.com/llsforset/blacklance/internal/board"

// NewBuiltinRegistry builds a Registry populated with all standard BlackLance
// scenario packs: everyday office workbench, local workflow, authorized
// security assessment, white-box code audit, and CTF competition mode.
func NewBuiltinRegistry() *Registry {
	r := NewRegistry()
	for _, p := range []Pack{
		BuiltinWorkbenchPack(),
		BuiltinWorkflowPack(),
		BuiltinPentestPack(),
		BuiltinAuditPack(),
		BuiltinCTFPack(),
	} {
		if err := r.Register(p); err != nil {
			panic("builtin mission pack invalid: " + err.Error())
		}
	}
	return r
}

// BuiltinWorkbenchPack is the default everyday office & document workbench pack.
func BuiltinWorkbenchPack() Pack {
	return Pack{
		Kind:                board.TaskWorkbench,
		Name:                "日常办公工作台",
		Summary:             "文档整理、表格汇总、经营月报、会议纪要与资料分析；1 主写 + 多只读协作，默认输出版本副本不覆盖原件，支持自动校验与人工确认交付。",
		PolicyName:          "workbench",
		InputMode:           InputWorkspace,
		AcceptanceMode:      AcceptDeliverableReview,
		LauncherHidden:      false,
		EnableChecklist:     true,
		EnableDeliverables:  true,
		RequireVerification: true,
		AllowSubmitFlag:     false,
		SkipBlitz:           true,
		RoleBasedTier:       true,
		PreserveOriginals:   true,
		DefaultConcurrency: ConcurrencyPolicy{
			MaxOperatorsPerTask: 8,
			MaxWritersPerTask:   1,
			MaxConcurrentTasks:  4,
			GlobalOperatorCap:   0,
			WritePolicy:         board.WritePolicySingleWriter,
			SliceMode:           SliceEscalatingRounds,
			MaxTaskDurationMin:  240,
		},
		Phases: []PhaseSpec{
			{ID: "explore", Label: "拆解与摸底", Description: "盘点输入文件结构、业务口径与待核查项"},
			{ID: "execute", Label: "生成交付物", Description: "唯一主写者产出版本化交付副本，只读协作者并行分析"},
			{ID: "verify", Label: "独立复核", Description: "自动核验文件完整、表头字段、金额勾稽或章节完整性"},
			{ID: "awaiting_review", Label: "等待验收", Description: "自动检查已过，等待人工查看文件后确认交付或退回修订"},
			{ID: "accepted", Label: "已验收交付", Description: "当前版本已通过必需检查与人工确认"},
		},
		ChatPresets: []ChatPreset{
			{Label: "月度经营报表", Prompt: "请把 /path/to/reports 目录下的销售与退货 CSV 汇总为月度经营报表 monthly.csv 和 summary.md，金额统一保留两位小数，异常项单独列出，不要覆写原始文件。"},
			{Label: "会议纪要整理", Prompt: "请整理 /path/to/notes 目录下的会议录音转写与文档，输出 minutes.md，包含议题结论、行动项、责任人和截止日期，业务口径交由我最终确认。"},
		},
		EnvToolsRule: `Everyday local document & data workbench mode: operate strictly inside the assigned workspace directory. Preserve all original input files untouched; stage working drafts in a temporary folder and commit final outputs via deliverable_commit so each revision is versioned under deliverables/vN/ with SHA-256 verification. Read-only analysts must never modify deliverables or source files. Inspect schemas, dates, and totals via compact Python scripts rather than dumping raw files into history, and verify exact column names, row counts, and reconciled totals before committing.`,
		PlannerMatrixHint: `WORKBENCH 1-WRITER + N-READER FORMATION:
Assign at most ONE non-read-only writer operator per wave (responsible for synthesizing and calling deliverable_commit) and up to MAXOPERATORS-1 read-only analyst/verifier operators partitioned across distinct input files, tables, or check dimensions (set read_only:true on all analysts and verifiers).
Use distinct (lane, scope_key) pairs so analysts never re-read the same file. Keep the final writer dependent on read-only discovery when large corpora are involved.`,
		DefaultGoalID:   "deliverable",
		DefaultGoalText: "完成本地资料处理并通过版本化交付物校验与验收",
	}
}

// BuiltinWorkflowPack handles structured local data/log/file pipelines.
func BuiltinWorkflowPack() Pack {
	p := BuiltinWorkbenchPack()
	p.Kind = board.TaskWorkflow
	p.Name = "本地工作流分析"
	p.Summary = "本地日志分析、SQLite/数据表核对与结构化交付物流水线；兼容既有 workflow 任务与 WFA 多轮协作。"
	p.ChatPresets = []ChatPreset{
		{Label: "本地日志与数据分析", Prompt: "帮我分析 /path/to/workspace 目录下的日志和 SQLite 数据库，整理时间线并输出核验后的 report.md。"},
	}
	return p
}

// BuiltinPentestPack handles authorized web/network security assessments.
func BuiltinPentestPack() Pack {
	return Pack{
		Kind:                board.TaskPentest,
		Name:                "授权安全评估",
		Summary:             "面向授权目标地址的系统化攻击面测绘、多维度正交排查与强制独立复核，默认长会话不断线。",
		PolicyName:          "engagement",
		InputMode:           InputHybrid,
		AcceptanceMode:      AcceptCoverageVerified,
		LauncherHidden:      false,
		EnableChecklist:     true,
		EnableDeliverables:  false,
		RequireVerification: true,
		AllowSubmitFlag:     false,
		SkipBlitz:           true,
		RoleBasedTier:       true,
		PreserveOriginals:   true,
		DefaultConcurrency: ConcurrencyPolicy{
			MaxOperatorsPerTask: 6,
			MaxWritersPerTask:   6,
			MaxConcurrentTasks:  3,
			GlobalOperatorCap:   12,
			WritePolicy:         board.WritePolicyParallel,
			SliceMode:           SliceLongSession,
			MaxTaskDurationMin:  240,
		},
		Phases: []PhaseSpec{
			{ID: "mapping", Label: "测绘建图", Description: "梳理端点、路由、认证体系与技术栈，建立覆盖清单"},
			{ID: "wide_hunt", Label: "并行排查", Description: "按覆盖清单分泳道并行检查各类风险并留存实证"},
			{ID: "verify_chain", Label: "独立复核与串联", Description: "强制独立 Verifier 复核确认结论、剔除误报"},
			{ID: "closure", Label: "收敛与报告", Description: "覆盖清单闭合并生成含核验标记的完整报告"},
		},
		ChatPresets: []ChatPreset{
			{Label: "Web 授权评估示例", Prompt: "帮我对 https://10.0.0.15:8443 做一次授权安全评估，重点排查越权读取、输入校验和文件处理问题，禁止拒绝服务(DoS)。"},
		},
		EnvToolsRule: `Authorized security-assessment mode: operate strictly within the listed target addresses, task rules, and forbidden-technique boundaries. Route HTTP/SOCKS traffic through the injected proxy variables (and configured jump-host egress when active). Use checklist_update to maintain the attack-surface coverage checklist (cite evidence_artifact_id before marking any item clean or finding), record every confirmed issue via record_finding with reproducible proof steps, and never look for CTF flags.`,
		DefaultGoalID:   "assessment-coverage",
		DefaultGoalText: "完成授权目标的系统化覆盖排查与独立复核并留存实证",
	}
}

// BuiltinAuditPack handles white-box source-code & artifact security audits.
func BuiltinAuditPack() Pack {
	return Pack{
		Kind:                board.TaskAudit,
		Name:                "源码安全审计",
		Summary:             "白盒源码与制品静态/数据流审计；按路由与模块并行覆盖，强制独立复核精确到 file:line。",
		PolicyName:          "engagement",
		InputMode:           InputWorkspace,
		AcceptanceMode:      AcceptCoverageVerified,
		LauncherHidden:      false,
		EnableChecklist:     true,
		EnableDeliverables:  false,
		RequireVerification: true,
		AllowSubmitFlag:     false,
		SkipBlitz:           true,
		RoleBasedTier:       true,
		PreserveOriginals:   true,
		DefaultConcurrency: ConcurrencyPolicy{
			MaxOperatorsPerTask: 6,
			MaxWritersPerTask:   6,
			MaxConcurrentTasks:  3,
			GlobalOperatorCap:   12,
			WritePolicy:         board.WritePolicyParallel,
			SliceMode:           SliceLongSession,
			MaxTaskDurationMin:  240,
		},
		Phases: []PhaseSpec{
			{ID: "mapping", Label: "架构与路由梳理", Description: "识别入口路由、鉴权拦截器与模块边界，建立审计清单"},
			{ID: "wide_hunt", Label: "模块并行审计", Description: "按模块与高危汇聚点并行追踪数据流与过滤逻辑"},
			{ID: "verify_chain", Label: "数据流独立复核", Description: "独立复核候选缺陷，排除不可达或已净化误报"},
			{ID: "closure", Label: "收敛与报告", Description: "输出精确 file:line、影响路径与修复建议"},
		},
		ChatPresets: []ChatPreset{
			{Label: "源码安全审计示例", Prompt: "帮我审计 /path/to/repo 目录下的后端源码，重点排查鉴权绕过、数据库查询构造和文件读取逻辑，给出精确文件行号。"},
		},
		EnvToolsRule: `White-box source-code & binary security audit mode: inspect the repository or artifacts inside your workspace directory systematically without modifying repository source files. Maintain module/sink coverage via checklist_update (requiring evidence_artifact_id before marking clean or finding), combine ast-audit-mcp, re-mcp, semgrep, rg/grep, and py_repl to trace caller-to-sink dataflows, and record each confirmed issue via record_finding citing exact file:line, severity, trigger path, artifact_id, and remediation.`,
		DefaultGoalID:   "code-audit",
		DefaultGoalText: "完成代码仓库高危安全缺陷系统排查并给出精确行号与独立复核证据",
	}
}

// BuiltinCTFPack wraps the existing CTF competition ladder with zero behavior change.
func BuiltinCTFPack() Pack {
	return Pack{
		Kind:                board.TaskCTF,
		Name:                "CTF 竞赛模式",
		Summary:             "平台限时赛专用 4 阶梯调度、多 Flag 计分与智能提示门禁（-mode ctf 零回归封装）。",
		PolicyName:          "ctf",
		InputMode:           InputPlatform,
		AcceptanceMode:      AcceptPlatformFlag,
		LauncherHidden:      true,
		EnableChecklist:     false,
		EnableDeliverables:  false,
		RequireVerification: false,
		AllowSubmitFlag:     true,
		SkipBlitz:           false,
		RoleBasedTier:       false,
		PreserveOriginals:   false,
		DefaultConcurrency: ConcurrencyPolicy{
			MaxOperatorsPerTask: 8,
			MaxWritersPerTask:   8,
			MaxConcurrentTasks:  3,
			GlobalOperatorCap:   12,
			WritePolicy:         board.WritePolicyParallel,
			SliceMode:           SliceEscalatingRounds,
			MaxTaskDurationMin:  480,
		},
		Phases: []PhaseSpec{
			{ID: "scout", Label: "侦察定级", Description: "快速识别赛道与难度"},
			{ID: "blitz", Label: "单兵突击", Description: "简单/中等题快速突破"},
			{ID: "squad", Label: "小队协同", Description: "正交泳道并行攻坚"},
			{ID: "dual_hetero", Label: "双路攻坚", Description: "难题推理档升级"},
		},
	}
}
