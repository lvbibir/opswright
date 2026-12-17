# AGENTS.md

适用于所有改动 Opswright 的人 (human) 与智能体 (agent) 的全局规则。写代码前先读它。

## 来源

Opswright 是 [SSHYard](https://github.com/Licoy/sshyard) (作者 [Licoy](https://github.com/Licoy)) 的二次开发版本, 以 AGPL-3.0 授权, 原始设计与实现归 SSHYard 项目所有。

## 硬性约束

- **纯原生界面。** 一切界面都用 MyGo `ui` (v0.10.0) 绘制。不得使用 webview、HTML、xterm.js, 也不得有任何形式的 HTML 兜底。
- **品牌色 #1984FC。** 颜色一律取自主题 (`c.Theme()`、`internal/theme`), 视图中不得硬编码十六进制色值。每个视图都要在浅色和深色下正常工作。
- **每个用户可见文案都要有 `en` 和 `zh-Hans` 两种语言**: 标签、提示、无障碍标签、错误信息和菜单项。把 key 加进两个 `locales/*.json` 目录文件, 重新生成 catalog, 并使用生成的访问器 (`m.OpenFilesHere()`)。这两种就是受支持的语言。
- **机密存放在本地加密凭证库中, 由同一个主密码打开** (`internal/keychain`): 一个随机的 32 字节主密钥封装 `secrets.enc` (XChaCha20-Poly1305), 它自身则用 Argon2id 在用户主密码下再封装一次, 存进旁边的 `master.enc` (`internal/vault`)。同一把密钥会缓存在本机自己的钥匙串里 (`mygo.Secrets`, 经由 `keychain.System`, 这是 `mygo.Secrets` 里唯一的条目), 因此本机无需输入密码即可打开该凭证库; 数据文件夹被带到另一台电脑、或另一个系统用户下时, 只有 `master.enc` 而没有这份缓存的电脑会询问一次密码, 之后那台电脑也会缓存该密钥。主密码从不保存。密码、私钥、口令、代理/转发的密码、片段正文、主机的启动命令、某台主机的 `su` 密码 (`keychain.HostElevate`, 用于应答其终端里的 `su -`)、AI 密钥、备份位置凭据、设备 MCP 令牌和已保存的主密钥, 都属于 `secrets.enc` 或 `master.enc`; 绝不能把机密明文写进 JSON、设置、日志或磁盘上的测试夹具。一次性机密只留在内存中。启动时先持有凭证库的生命周期锁读取元数据, 再用缓存密钥尝试静默解锁 (`TryUnlock`, 无需密码); 没有该缓存的电脑保持锁定, 由锁屏询问。凭证库处于锁定时, 原生应用仍可使用。只有明确需要已保存机密的用户操作才请求异步解锁, 由锁屏用主密码应答; 失败一次会显示锁屏的错误和退避。自动转发、设备 MCP 和自动备份都等待解锁。生产版没有内存兜底, 钥匙串无法读取或写入只意味着本机会询问密码, 绝不会阻塞应用。关于页面可以修改密码 (重新封装同一把主密钥, 因此无需重新加密任何机密), 也可以忘记本机缓存的密钥 (`ForgetSystem`)。删除某个 owner 会一并删除其加密机密条目。不提供与任何旧布局的迁移或兼容。
- **可携带的机密只能通过端到端加密的 vault 离开本机** (`internal/vault`): 备份文件是压缩归档 (`internal/backup`), 用随机 vault 密钥封装, 而该密钥又包在用主密码经 Argon2id 派生的密钥之下, 压缩、加密和派生全部在本地完成; 旧版 JSON 载荷仍可恢复。没有单独的备份密码: 导出和备份位置都用一把 vault 密钥封装, 该密钥在主密码设置或变更时由主密码派生一次 (`keychain.BackupKey`, 存于 `secrets.enc`), 因此只有这一个密码能在本机或任何其他设备上打开它们, 设置里的"无变化"摘要也跨次运行保持稳定。缺少这把密钥的凭证库 (它出现之前的, 或旧安装留下的) 不会被静默打开: 锁屏会询问主密码, 由它生成该密钥 (`ensureBackupKey`); 而 `secrets.enc` 没有配套 `master.enc` 的旧安装, 则通过封装它已持有的密钥 (`SealPassword`) 取得它的首个密码, 机密不丢。发往备份位置的自动备份默认关闭, 需手动开启; 定时备份到本机某个文件夹则默认开启。备份位置 (WebDAV、自行实现 SigV4 的 S3、用个人访问令牌的 GitHub gist) 只接收已封装的文件, 绝不覆盖另一台设备的文件, 也只清理本机自己的。定时备份把同样的已封装文件写入本机某个文件夹 (数据文件夹旁边的 `opswright_bak`, 除非用户另选), 并按选定数量只清理本机自己的文件; 它不需要备份位置, 也不存储自己的任何东西。备份默认包含机密, 也可选择省略, 但绝不包含本机主密钥 (也不含 `master.enc`)、设备 MCP 令牌、备份位置及其凭据 (也不含定时备份的文件夹和计划)、应用锁 (`applock.json` 及其退避), 以及任何关于本机 SSH 密钥的内容 (已记住的密钥口令和 `localkeys.json`, 后者记录每台主机上次用哪把密钥登录)。唯一的明文例外是主机列表自身的导入与导出: 用户既选择导出、又选择包含机密的 CSV 会把密码明文写出, 前面有警告; 它从不自动写出, 从不送往备份位置, 其导出勾选项默认关闭。恢复只接受属于该备份中条目的机密, 并用目标设备的主密钥重新加密。机密以单次加密文件写入提交; 元数据失败会触发补偿性回滚, 但不宣称对 `hosts.json` 和 `secrets.enc` 具备崩溃原子性。恢复会整体采用备份的偏好设置, 包括布局、字体和会话日志文件夹, 唯独排除只属于目标设备的那些: 背景图、MCP 端点、备份位置与定时备份的文件夹和计划。
- **应用锁站在所有窗口前面并隐藏机密** (`internal/applock`): 它只用主密码打开, 别无其他, 自身没有密码, 也没有一次性验证码, 并且保存在数据旁边的 `applock.json`, 绝不进设置或备份; 该文件只保留窗口何时自行隐藏、以及失败尝试的上限退避, 从不保留任何能打开它的东西。手动加锁 (`actLock` 快捷键、托盘、设置) 会丢弃内存中的主密钥 (`Keychain.Lock`), 停掉智能体端点 (`stopMCP`: MCP、开放 API 与 Skill, 连带断开它上面每个连接), 并显示锁屏直到输入密码; 解锁时端点按设置重新启动; 该次运行之后只用密码应答, 下次启动则再次用本机缓存的密钥打开。空闲分钟数以及锁屏或休眠 (`Platform.HideWindows`) 只隐藏窗口, 什么都不询问。锁定期间每个窗口只绘制自己的锁屏和托盘, 快捷键和主机命名通知什么都不运行, 而用户自己的会话、转发、传输和备份照常进行; 任何需要已保存机密的操作都等待解锁。忘了主密码的唯一出路是锁屏上的重置: 它先删除所有已保存的机密 (`Keychain.Wipe`, 在凭证库锁定时也能工作), 再删除应用锁, 保留锁屏并重启应用; 下次启动会在读取数据文件夹之前删掉其余部分 (主机、设置、布局、已知主机、AI 历史和审计、备份位置、背景、`master.enc`) (`finishReset`), 因此应用锁隐藏过的东西不会露出。新增数据文件必须加进 `resetFiles`。
- **绝不提交密钥文件** (`*.key` 已被忽略; 更新签名密钥留在仓库之外)。
- **版本号只存在于 `mygo.json`。**

## 图标: 动作用 Remix Icon, AI 品牌用 LobeHub, 文件内容用 Material Icon Theme

- 所有界面/动作图标 (不含下面文件/文件夹内容的美术) 都来自 [Remix Icon](https://remixicon.com/) **v4.8.0**, 以 vendored 方式内置在 `internal/icons/svg/` (Apache-2.0; `internal/icons/LICENSE` 和 `NOTICE` 必须保留)。未确认许可证前不要升过 4.8.0: 4.9+ 使用 "Remix Icon License v1.0"。
- **唯一的例外是 Docker 鲸鱼** (`icons.Docker`, `internal/icons/svg/docker.svg`): Remix Icon v4.8.0 里没有鲸鱼, 而 `ship-2` 与文件管理太像, 所以它原样取自 Material Icon Theme v5.40.0 的 `docker.svg` (与 `internal/fileicons/svg/docker.svg` 是同一个文件, MIT, 来源与校验和记在 `resources/licenses/material-icon-theme/` 和 `internal/icons/NOTICE`)。`ui.Icon` 只画 SVG 的覆盖范围, 因此它和别的图标一样跟随文字颜色, 不保留自身的蓝色; 它没有 `-fill` 变体, 激活态用同一个图标 (`IconButton.On` 传 `nil`)。鲸鱼是 Docker 的商标, 只用来标识 Docker 工具。除它之外, 不要再往 `internal/icons/svg/` 里放非 Remix Icon 的美术。
- AI 提供商和模型品牌图标只来自 [LobeHub Icons](https://icons.lobehub.com/), 以 vendored 方式内置在 `internal/aibrands/png/`, 附固定版本、`LICENSE` 和 `NOTICE`, 并由 `internal/aibrands/gen.go` 缩放到界面绘制的尺寸 (见 `NOTICE`)。有官方 `-color` 变体时就用它; 没有的保留官方浅色/深色美术。原生位图渲染不做主题着色, 首次使用时解码, 绝不在运行时抓取美术资源。
- 模型的图标用 `aibrands.Model(modelID, provider)`, 先按模型名匹配, 未知模型再回落到 `aibrands.Provider(provider)`。按当前主题选择 `Light`/`Dark`; 匹配绝不能改写发给 API 的模型 ID。新品牌和模型系列加进这个共享包, 绝不做每视图各写一套的匹配。
- 文件和文件夹内容图标只来自 [Material Icon Theme](https://github.com/material-extensions/vscode-material-icon-theme) **v5.40.0**, 以 vendored 方式原样内置在 `internal/fileicons/svg/`; 查找用 `fileicons.Lookup(basename, isDir)`, 未知项用上游默认值。用 `ui.Image` 渲染它的 `Light`/`Dark` SVG 以保留原始颜色, 绝不做主题着色或在运行时下载美术资源。这一例外只适用于文件/文件夹内容, 不适用于界面动作。把所有 MIT、适用的 Apache-2.0、Pictogrammers 和来源声明保留在 `resources/licenses/material-icon-theme/`, 它随应用一起分发。
- 不得使用任何其他图标集、图标字体, 也不得在视图里手绘 SVG 路径。
- Remix 动作图标用 `-line` 风格。只有激活状态才用对应的 `-fill`, 通过 `IconButton.On` 传入。
- 不为图标/logo 美术、图标目录或图标查找映射添加测试 (见"测试与检查": 只测逻辑)。
- 新增一个图标:
  1. 从 RemixIcon `v4.8.0` tag 里把 `icons/<Category>/<name>.svg` 原样复制到 `internal/icons/svg/`。
  2. 在 `internal/icons/icons.go` 里加一个变量, 按含义而非形状命名: `Upload = load("upload-2-line")`。

## 应用图标

- 源文件是 `icon/logo.jpg`。`resources/icon.png` (Windows 图标)、`resources/icon-dev.png` (`mygo dev` 应用, 不随发布) 和 `icon/logo-ui.png` (界面绘制的 logo) 都由它生成: 绝不手工编辑。改过 logo 后, 运行 `go run icon/gen.go` 并提交 logo 及每个生成文件。
- 源码不要放进 `resources/`: 那里的一切都随应用发布。

## IconButton 与文本 Button

- 每个只有图标的动作都是 `IconButton` (`internal/app/iconbutton.go`)。不要用 `ui.ButtonBase` 或 `ui.Icon` 加点击处理去拼临时的可点击图标。
- `Label` 必填, 来自 locale catalog。它同时是提示和无障碍标签, 所以要命名动作, 而不是图标。
- 处于开启状态用 `Active` (配合 `On`), 开关用 `Toggle`, 动作无法执行时用 `Disabled`, 破坏性动作用 `Danger`, 密集行里用 `Size: Small`。
- 悬停、按下、激活和聚焦样式都来自主题强调色。不要在各调用点重新设定样式。
- 文本 `Button` / `PrimaryButton` 只用于对话框或表单的主操作。

## 右侧栏: 它打开的一切都是可拖拽面板

- 除非任务明确另有要求, 右侧栏打开的每个窗口 (系统监控、进程占用、主机详情、片段、命令历史、广播、会话日志以及任何新增的) 都和文件面板一样, 是工作区面板: 绝不是固定的列、抽屉, 也不是挨着面板再堆一个面板。
- **例外: Docker 管理是主窗口内的模态弹窗** (`a.dockerWindow`, `internal/app/docker.go`), 不是窗格 — 容器表格的列 (名称、镜像、状态、CPU、内存、端口) 需要宽度, 右栏那点宽度放不下。它由右侧栏按钮开关 (`ToggleDocker`), 打开时锁定当时的聚焦会话, 关闭即停止轮询; 容器详情、日志、删除确认仍是叠在它上面的 sheet。`internal/layout` 里没有 Docker 这个 kind: 旧布局里保存的 Docker 窗格在恢复时被丢弃并提示 (`layoutrestore.go`), 不要再把它加回 `isTool`。
- 这样的工具是一个 `layout.Kind`, 列在 `isTool` (`internal/app/toolpane.go`) 里, 在 `nameTools` 中命名, 图标在 `kindIcon` 中, 由 `toolPaneView` 绘制。它的标题栏可把它拖到任意面板边缘或另一个标签页上, 分割线可调整它的尺寸。标题栏放它的名称、它自己的动作和关闭按钮; 主体没有自己的标题栏。
- 右侧栏用 `ToggleTool` 切换它, 用 `toolHere` 点亮它; 只负责显示它 (通知、链接) 的代码用 `ShowTool`。每个工作区各有一个: 从另一个标签页切换会把它带到聚焦面板旁边。它从不占据标签页的焦点, 所以它在 `a.focused()` 上工作。布局保存它在哪里 (一个不挂在任何主机上的面板, 每种一个), 从不保存它显示什么。

## 设计系统

- 参照: macOS 27 (Liquid Glass)。强调色始终是 #1984FC。
- 只用这套字号 (`Caption 11, Footnote 12, Body 13, Title3 15, Title2 17, Title1 22`); 间距只用 `theme.Space(n)` (4px 网格); 圆角只用 `Radius*` 令牌; 阴影只用 `Shadow.*` 令牌。新令牌需要在 `internal/theme/theme_test.go` 里有测试。
- 身份色来自 `theme.Tint(id)` / `TintAt(i)`。横幅 (banner) 是圆角的, 以 α .12 着色, 配一条同色边框和一个 Remix 图标。
- 表单页和对话框用 `internal/app/style.go` 里的 `sheet()`。它们的第一个字段必须自动聚焦并使用 `focusHold`, 这样不用点击就能输入。表单页和设置里的按钮是药丸形 (`Capsule`)。
- 无模糊的玻璃: MyGo 在这里没有背景模糊, 所以玻璃用 alpha 填充、发丝线和柔和阴影来近似。不要用图片或 webview 伪造模糊。

## 键盘

- 应用级快捷键用 `appMods` (Ctrl+Shift), 以便终端能处理裸 Ctrl+字母。新增应用快捷键必须走 `isAppShortcut`, 让终端让出该键。
- 在 Windows 上, 终端用 Ctrl+V 粘贴、用 Ctrl+C 复制选区。没有选区时, Ctrl+C 交给 shell。Shift+Insert 始终粘贴; Ctrl+Insert 有选区时复制, 没有选区时照常发给程序。
- 不要占用平台标准的编辑快捷键 (⌘A、⌘C、⌘V 及其等价键)。
- 用户可以录制自己的快捷键 (`settings.Shortcuts`)。新增应用快捷键就是 `actions` (`internal/app/keymap.go`) 里的一条, 调度器、`isAppShortcut`、菜单、快捷键页面和命令面板都读它; 绝不用硬编码的 `c.Shortcut` 去占键。录制的快捷键必须带 `shortcutMods`, 少数动作的默认键除外 (`shortcutRule` 里 `tabStep`、`quickCommandsKey` 放行的那些)。采纳命令建议 (`actTermSuggest`, 键名 `terminalAcceptSuggestion`) 仅由终端处理, 默认 →、End、Super+→; 录制后替换整组默认键, 只接受 Tab、→、End、F1–F12 或带 Ctrl/Alt/Super 的组合, 不占用 Ctrl+C 与终端剪贴板快捷键, Tab 优先采纳路径候选项。

## 测试与检查

- **纯文档改动: 不跑任何测试。** 改为审查文档 diff。
- **代码改动: 除非当前任务明确要求更宽的验证, 只跑覆盖被改动或新增行为的单元测试。** 用 `go test -race -count=1 ./path/to/package -run '^(TestAffected|TestNew)$'` 选出受影响的包和测试名; 把示例包名和测试名换成实际相关的那些。不要跑全量测试 (`go test ./...`、`go test -race ./...` 或等价命令), 也不要跑无关测试。仅凭一次提交或推送不足以放宽测试范围。
- 缺少相关单元测试时, 在合适的地方补上有针对性的覆盖, 并报告剩余的覆盖缺口; 不要用全量测试代替。
- **只测逻辑; 不测界面和图像。** 不要写关于界面外观或布局的测试: 不截图、不做像素采样 (`tt.Image()`、`RGBAAt`), 不测颜色、尺寸、位置或边界、换行、滚动偏移、提示或无障碍标签、光标、悬停/焦点/按下样式、图标, 也不测跨语言和主题的渲染。纯界面改动不需要测试。改为测行为和状态: 持久化数据、机密及其回滚、授权与解锁、连接、已发出或已扣下的命令、传输、错误和安全闸门。优先直接调用逻辑或处理器; 只有当行为无法用别的方式触达时, 才通过 `ui.Tester` 驱动一个流程, 而且此时断言状态, 不断言绘制出来的东西。绑定到 TextInput 的字段会在下一帧被输入框自身的状态覆盖; 这类流程要调用处理器来驱动, 而不是设置字段再点击。
- 改动的 Go 文件保持 `gofmt` 格式化; 任何必要的 `go vet` 检查都限定在受影响的包。除非当前任务明确要求, 不要跑全仓库或跨平台的检查。
- 编辑 `locales/*.json` 之后, 重新生成 catalog (`go tool mygo build` 会先跑同一步: 访问器有变化就写出, catalog 有错就构建失败; 但生成结果要一起提交, 所以改动后仍要显式跑一次):

```sh
GOFLAGS=-mod=mod go run github.com/egoist/mygo/cmd/mygo generate
```

- 只用 MyGo 自己的 `go tool mygo build` 构建, 绝不用手工打包 (`MYGO_UPDATER_PRIVATE_KEY` 可选: 带上它才会额外产出签名更新包、增量包和 `update-<platform>.json`, 日常构建不设它也只出可执行文件和安装包):

```sh
MYGO_UPDATER_PRIVATE_KEY="$(cat path/to/mygo-update.key)" \
go tool mygo build \
  -platform windows/amd64,linux/amd64 -o dist
```

## 本仓库的本地开发

本仓库在 Linux (CachyOS) 上原生开发, 交付 Windows 与 Linux 客户端。本机的环境、日常循环和注意事项都写在 [docs/development.md](docs/development.md) (中文) 里, 并随本机环境变化而更新: 这里只指向它, 不复述它的内容。在这台机器上构建、运行或打包任何东西之前先读它。

## 提交

- 每次提交都走 git-commit skill: 暂存这次逻辑改动, 再由它读 diff 推导出 conventional 类型、scope 和描述。绝不凭对改动的记忆手写提交信息。
- 提交信息用中文: 描述和正文是中文, conventional-commit 关键字和代码区域 scope 保持英文, 例如 `feat(broadcast): 同步键盘输入时快捷指令也发往其他终端`。git-cliff 按该关键字分组发布说明 (`cliff.toml`), 所以前缀本身从不翻译。
- 一次提交一个逻辑改动。`bump.sh` 的发布提交保持它精确的英文措辞 (`chore(release): bump version to <x.y.z>`): `cliff.toml` 按该模式跳过它, 翻译过的版本会漏进发布说明。

## CI 与发布

- CI 是 GitHub Actions (`.github/workflows/ci.yml`、`release.yml`); 只要还启用着, 两个都必须保持绿色, 失败要修而不要靠关掉 CI 绕过。本仓库是个人自用, 也可以整体禁用它 (仓库的 Settings → Actions), 那样就不跑任何 CI。`ci.yml` 在每次推送到 `main`、每个 `v*` tag 以及手动触发时跑完整的检查、测试和构建; 只触碰 `docs/`、Markdown 或 `LICENSE` 的 `main` 推送会跳过, 更新的一次 `main` 推送会取消更早的运行, 其他分支和 pull request 什么都不跑, 而 `bump.sh` 的发布提交只在它的 tag 上被检查 (本仓库是公开仓库, Actions 分钟数免费, 这些规则只为避免无谓的重复运行)。与某个已在 `main` 上通过运行的提交相比, 只差 `mygo.json` 版本号和被跳过文件的 tag 提交会复用那次运行 (`.github/ci-reuse.sh`, 若仍在运行则等待它): 不跑测试, 稳定 tag 连构建也不跑, 因为 `release.yml` 会构建并签名; 要让它的文件列表与 `paths-ignore` 保持一致。因此推送前的本地验证仍遵循上面的按改动范围限定规则, 包括纯文档豁免; 发布 tag 还要等 `ci.yml` 在该 tag 上跑完。
- `v<version>` 是稳定发布: `release.yml` 构建、签名并验证每个平台, 等 `ci.yml` 在同一 tag 上通过, 然后以 latest 发布, 附上所有资产、`SHA256SUMS` 和发布说明 (签名密钥: `.github/RELEASING.md`)。CI 或构建失败则什么都不发布: 重跑失败的 job。
- 发布说明来自上一个稳定 tag 以来的 conventional commits, 经由 `cliff.toml` (git-cliff): 发布正文另外加上下载链接, 更新清单 (应用内的更新窗口) 只拿发布说明。
- `v<version>-beta-<yyyymmddhhmmss>` 是内部 beta: 只有 `ci.yml` 运行, 它从不创建 Release, beta 构建也没有更新通道。时间戳必须是 2020–2099 年间的真实 UTC 时间。
- 任何 tag 的基础 `<version>` 必须等于 `mygo.json` 的版本号, 否则构建失败。
- 发布流程: 跑本地检查, 然后 `./bump.sh -v <x.y.z> -p`: 它设置 `mygo.json` 的版本号, 提交 `chore(release): bump version to <x.y.z>` (不入发布说明), 打 tag `v<x.y.z>` 并推送两者。智能体绝不自己推送 tag。
