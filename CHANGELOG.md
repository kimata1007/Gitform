# Changelog

## [v0.0.8](https://github.com/kimata1007/Gitform/compare/v0.0.7...v0.0.8) - 2027-01-02

- Stop monitoring GitHub reviews and CI by @gitform-app[bot] in https://github.com/kimata1007/Gitform/pull/46

## [v0.0.7](https://github.com/kimata1007/Gitform/compare/v0.0.6...v0.0.7) - 2027-01-02

- Document reviewable commit and PR scope by @gitform-app[bot] in https://github.com/kimata1007/Gitform/pull/43
- Reduce GitHub API monitoring load by @gitform-app[bot] in https://github.com/kimata1007/Gitform/pull/45

## [v0.0.6](https://github.com/kimata1007/Gitform/compare/v0.0.5...v0.0.6) - 2026-12-26

- Document the Gitform agent workflow by @kimata1007 in https://github.com/kimata1007/Gitform/pull/41

## [v0.0.5](https://github.com/kimata1007/Gitform/compare/v0.0.4...v0.0.5) - 2026-12-26

- Generate agent tokens locally by @kimata1007 in https://github.com/kimata1007/Gitform/pull/39
- Document Gitform agent and controller startup by @kimata1007 in https://github.com/kimata1007/Gitform/pull/38

## [v0.0.4](https://github.com/kimata1007/Gitform/compare/v0.0.3...v0.0.4) - 2026-12-26

- Support registering multiple repositories at once by @kimata1007 in https://github.com/kimata1007/Gitform/pull/35
- Configure Gitform transport and token authentication by @kimata1007 in https://github.com/kimata1007/Gitform/pull/37

## [v0.0.3](https://github.com/kimata1007/Gitform/compare/v0.0.2...v0.0.3) - 2026-12-23

- docs: define Local Agent and Remote Controller architecture by @kimata1007 in https://github.com/kimata1007/Gitform/pull/20
- ローカルエージェントとコントローラーを分離する by @kimata1007 in https://github.com/kimata1007/Gitform/pull/22
- 分離アーキテクチャの自己レビューで見つかった不具合を修正する by @kimata1007 in https://github.com/kimata1007/Gitform/pull/23
- PR再オープン復旧後に許可状態を再取得する by @kimata1007 in https://github.com/kimata1007/Gitform/pull/24
- Use macOS 15 runner after macOS 26 allocation failures by @kimata1007 in https://github.com/kimata1007/Gitform/pull/32
- Limit CI and CLI releases to Linux by @kimata1007 in https://github.com/kimata1007/Gitform/pull/33
- GitHubの既存履歴を利用してGit packを差分転送する by @kimata1007 in https://github.com/kimata1007/Gitform/pull/25
- Reuse the PR base for new branch Git transfers by @kimata1007 in https://github.com/kimata1007/Gitform/pull/27
- Reuse remote HEAD for push-only branch transfers by @kimata1007 in https://github.com/kimata1007/Gitform/pull/29
- Document transfer base negotiation and update sequence diagram by @kimata1007 in https://github.com/kimata1007/Gitform/pull/30
- Document offline reconciliation behavior by @kimata1007 in https://github.com/kimata1007/Gitform/pull/26
- Push the verified commit prefix while later commits are pending by @kimata1007 in https://github.com/kimata1007/Gitform/pull/28

## [v0.0.2](https://github.com/kimata1007/Gitform/compare/v0.0.1...v0.0.2) - 2026-12-19

- Verify and finalize public releases after tagpr by @kimata1007 in https://github.com/kimata1007/Gitform/pull/18

## [v0.0.1](https://github.com/kimata1007/Gitform/commits/v0.0.1) - 2026-12-18

- docs: introduce Gitform by @kimata1007 in https://github.com/kimata1007/Gitform/pull/1
- docs: define Gitform architecture and lifecycle by @kimata1007 in https://github.com/kimata1007/Gitform/pull/2
- ci: check Go formatting and lint by @kimata1007 in https://github.com/kimata1007/Gitform/pull/4
- docs: require latest stable and pinned dependency versions by @kimata1007 in https://github.com/kimata1007/Gitform/pull/5
- /goal by @kimata1007 in https://github.com/kimata1007/Gitform/pull/3
- feat: migrate agent transport to Echo HTTPS and mTLS by @kimata1007 in https://github.com/kimata1007/Gitform/pull/6
- docs: AgentのHTTPS・mTLS移行をアーキテクチャ文書と図に反映 by @kimata1007 in https://github.com/kimata1007/Gitform/pull/7
- fix(helm): accept externally managed GitHub authentication by @kimata1007 in https://github.com/kimata1007/Gitform/pull/8
- fix: detect and report GitHub authentication loss and recovery by @kimata1007 in https://github.com/kimata1007/Gitform/pull/9
- Add CLI distribution workflow by @kimata1007 in https://github.com/kimata1007/Gitform/pull/10
- Prepare Docker and Helm OCI distribution by @kimata1007 in https://github.com/kimata1007/Gitform/pull/11
- Manage release tags with tagpr by @kimata1007 in https://github.com/kimata1007/Gitform/pull/15
- Document CLI, Docker and Helm installation by @kimata1007 in https://github.com/kimata1007/Gitform/pull/12
- Install verified GitHub CLI in container by @kimata1007 in https://github.com/kimata1007/Gitform/pull/14
- GitHub App 認証に移行しローカル・Docker・Helmで共通化 by @kimata1007 in https://github.com/kimata1007/Gitform/pull/17
