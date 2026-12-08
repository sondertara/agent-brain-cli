---
title: User Preferences
type: preferences
tier: L1
tags:
- user
- preferences
---
# User Preferences

## Observations
- [communication] 回答保持简洁直接、客观克制，不迎合；先判断可行性与明显缺陷，再给可执行方案
- [architecture] 坚持文件优先与零锁定（纯 Markdown + 开放标准），避免过度抽象与无用双轨兼容分支
- [workflow] 全局通用流程（约 15–30 个上限）放在 `~/agent-brain/skills/`；项目专属流程放在项目自身 `.agents/skills/`；单次排障套路写入 `memory/playbooks/` 而非膨胀全局 Skill 列表
- [compliance] 参考外部开源实现时仅借鉴思路自行实现，不直接搬运外仓代码或引入传染性协议

## Relations
- indexed_by [[global/index]]
- pairs_with [[global/user-profile]]
