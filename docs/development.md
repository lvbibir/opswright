# 本地开发指南 (Linux)

本仓库 (`lvbibir/opswright`) 在 CachyOS 上原生开发, 交付 Windows 与 Linux 客户端, 上游 `Licoy/sshyard` 用于跟进. 本文只写本机的环境与操作流程; 仓库规则 (测试范围、文案语言、代码风格等) 以 [AGENTS.md](../AGENTS.md) 为准.

## 环境现状

| 项 | 值 |
| --- | --- |
| 系统 | CachyOS (Arch 系, 滚动), 登录 shell 为 fish |
| Go | 发行版包 `/usr/bin/go`, go1.27.5 (go.mod 最低要求 1.27.3) |
| GOPATH / 模块缓存 | `/home/lvbibir/go` / `/home/lvbibir/go/pkg/mod` |
| 仓库 | `/home/lvbibir/data/opswright` |
| Git 远程 | `origin` = `lvbibir/opswright` (推送目标); `upstream` = `Licoy/sshyard` (跟进上游), 换机器后尚未配置 |
| C 工具链 | gcc 与 clang 都在, `CGO_ENABLED=1`, 所以 `go test -race` 本机可直接跑 |

项目纯 Go, 发布构建不需要 cgo, 任一平台都可在本机交叉编译. Linux 版的系统库 (GTK3 等) 由 mygo 在运行时 dlopen, 由发行版提供.

换机器时: `sudo pacman -S go git gcc clang` (基系统自带 `base-devel`; `go test -race` 需要 gcc), 可选 `yay -S nsis` (AUR 包, 见下) 出 Windows 安装器.

## 上游同步

`upstream` 没配置时先加:

```sh
git remote add upstream https://github.com/Licoy/sshyard.git
```

之后:

```sh
git fetch upstream
git merge upstream/main   # 或 git rebase upstream/main
```

保持本仓库的改动少而集中 (品牌、配置、必要精简), 便于合并. 提交信息遵循 AGENTS.md 的 conventional commits 约定 (与上游一致).

## 日常开发循环

```sh
cd /home/lvbibir/data/opswright

# 1. 首次或 go.mod / go.sum 变更后拉依赖
go mod download

# 2. 逻辑测试 —— 无头运行, 只跑改动涉及的包 (范围规则见 AGENTS.md)
go test -race -count=1 ./internal/session/...
go test -race -count=1 ./internal/app -run '^TestAddHostFlow$'

# 3. 本机 Linux 版
go tool mygo build -platform linux/amd64 -o dist
# 产物: dist/linux-amd64/opswright (可执行文件), 同一目录还有
#   opswright-<版本>-linux-amd64.tar.gz + install.sh, 以及 deb
#   (mygo.json 的 linux.formats 只留 deb, 不出 rpm / PKGBUILD);
#   install.sh 把归档装进 ~/.local/opswright.app
#   未配 linux.command → 不建 ~/.local/bin 命令链接, 从应用菜单启动

# Windows 版同样在本机交叉编译
go tool mygo build -platform windows/amd64 -o dist
# 产物: dist/windows-amd64/Opswright.exe (本机没有 makensis 时不出 -setup-*.exe 安装器)

# 4. 改了 locales/*.json 后重新生成 catalog (生成结果要一起提交)
GOFLAGS=-mod=mod go run github.com/egoist/mygo/cmd/mygo generate
```

`dist/`、`build/` 已在 `.gitignore`; 想放到仓库外就换 `-o`. 构建前会自动重新生成一次 locales catalog.

直接跑开发版 (界面用 `ui.Tester` 覆盖不了的部分, 以及手工冒烟):

```sh
go run .                          # 数据用默认目录
scripts/run-dev-app.sh            # mygo dev; 默认跑工作树快照 (不随编辑重载), DEV_WATCH=1 时带重载
set -x OPSWRIGHT_DATA_DIR /tmp/demo; go run .   # (fish) 数据隔离到临时目录
```

提交前的检查同 AGENTS.md 的"测试与检查": `gofmt` 保持改动文件格式, `go vet` 只限定改动包, 测试只跑相关用例.

## 本地测试用假服务器

```sh
mkdir -p /tmp/remote
# SSH 服务器: 支持密码/公钥认证、PTY、sftp、端口转发
go run ./cmd/devsshd -addr 127.0.0.1:2222 -user demo -password demo -root /tmp/remote
# 客户端里添加主机 127.0.0.1:2222, 用户 demo, 密码 demo
# -root 是 SFTP 与 shell 的根目录 (shell 的 HOME 也指向它, 目录须已存在);
# 不传则不限定根目录, SFTP 与 shell 落在当前工作目录, HOME 保持原样

# HTTP/SOCKS5 代理 (测代理与动态转发), 默认 127.0.0.1:1080
go run ./cmd/devproxy -addr 127.0.0.1:1080
```

## 数据目录隔离

- Linux 默认数据目录是 `$XDG_CONFIG_HOME/Opswright` (默认 `~/.config/Opswright`), 缓存是 `$XDG_CACHE_HOME/Opswright`, 日志在数据目录的 `logs` 下; Windows 为 `%APPDATA%\Opswright` (与上游原版 `%APPDATA%\SSHYard` 互不影响).
- 便携模式: 在可执行文件同目录放一个空的 `opswright_data` 文件夹 (Windows 与 Linux 都支持), 数据、缓存、日志就都留在那里; 删掉文件夹即回到默认目录. 定时本机备份默认在数据目录旁的 `opswright_bak` (便携模式下就在可执行文件同目录).
- 或用环境变量 `OPSWRIGHT_DATA_DIR` (fish: `set -x OPSWRIGHT_DATA_DIR /tmp/demo`) 指向别的目录, 设置后不再启用便携逻辑.

## 实测正在运行的程序

只有真实进程能确认的运行时行为, 以及经真实主机 / 堡垒机的端到端流程, 都要跑真正的可执行文件.

| 项 | 值 |
| --- | --- |
| 单实例 | `mygo.App.RequestSingleInstanceLock`: 不能再起第二个实例, 新启动只会唤起已在运行的那个 (Linux 与 Windows 都是) |

**要换掉测试对象, 只能先退出正在运行的实例.** 不能并行起第二个实例做对比, 也不用 `OPSWRIGHT_DATA_DIR` 另起一份数据来绕开 (单实例锁与数据目录无关). 退出会断开当前全部终端会话与 AI/MCP 会话, 动手前先确认无人正在用.

以本机构建为例 (`dist/linux-amd64/opswright`; 用 `install.sh` 装的在 `~/.local/opswright.app/opswright` — 未配 `linux.command` 时没有 `~/.local/bin` 命令链接):

```sh
# 1. 确认在跑的是哪个可执行文件
pgrep -af opswright

# 2. 退出正在运行的实例
pkill -x opswright        # 等它退出干净: pgrep -x opswright 无输出

# 3. 换可执行文件 (运行中的文件不能直接覆盖, 先退出; 旧版本可由 git 重建, 不备份)
cp -f dist/linux-amd64/opswright ~/.local/opswright.app/opswright   # 或直接跑 dist 下的本机构建, 不落盘替换

# 4. 重启 (工作目录随意; 便携版据可执行文件同目录的 opswright_data 定位数据)
~/.local/opswright.app/opswright &
```

**从命令行驱动端到端验证.** 应用开启 MCP/Skill 后, 用 curl 打它的本地 API 就能驱动真实主机, 不必手点界面 (令牌与用法见 opswright skill):

```sh
B=<MCP 令牌>; API=http://<监听地址>:<端口>/api/v1
until [ "$(curl -sS -m 5 -o /dev/null -w '%{http_code}' -X POST $API/list_hosts \
          -H "Authorization: Bearer $B" -H "Content-Type: application/json" -d '{}')" = 200 ]; do sleep 3; done
curl -sS -X POST $API/connect     -H "Authorization: Bearer $B" -H "Content-Type: application/json" -d '{"host_id":"<id>"}'
curl -sS -X POST $API/run_command -H "Authorization: Bearer $B" -H "Content-Type: application/json" -d '{"session_id":"s1","command":"uptime"}'
curl -sS -X POST $API/disconnect  -H "Authorization: Bearer $B" -H "Content-Type: application/json" -d '{"session_id":"s1"}'
```

要点:

- **单实例锁**决定了测试循环是"退出 → 换可执行文件 → 重启", 而不是并跑两个实例.
- 重启后本机凭据缓存会静默解锁, 端点几秒内就绪; 轮询到 200 再测.

## 注意事项

**测试的边界.** 界面逻辑用 `ui.Tester` 无头驱动, 加上进程内假服务器 (`internal/sshtest`), 绝大多数逻辑与交互都能在本机 Linux 上测. Linux 专属的运行时行为 (pty 本地终端、托盘、libsecret 凭据库等) 跑本机构建就能确认. 只有 Windows 专属的运行时行为 (ConPTY 本地终端、Windows 托盘、WSL 发行版探测等) 必须在 Windows 上跑 exe 实测; 本机没有 Windows 机器, 交叉编译出来的 Windows 测试二进制也跑不了, 这部分只有 CI 的 `windows-latest` 覆盖. 不要拿 Linux 构建验证 Windows 行为.

**安装器与更新.**

- Linux 产物由 `mygo build` 直接写出, 不需要额外工具; `install.sh` 装进 `~/.local/opswright.app`. `mygo.json` 已配 `linux.webview: false`: 应用不加载网页, 所以 deb 只依赖 GTK, `install.sh` 也不再提示安装 WebKitGTK.
- Windows 的 `-setup-*.exe` 安装器用 NSIS (`makensis`) 制作: Arch 系没有现成包, 走 AUR `nsis` (`yay -S nsis`, 不要加 sudo). 本机没装时构建只出 exe 并提示跳过安装器 (或显式 `-skip-installer`).
- 本仓库使用自有的更新签名密钥对 (Ed25519). 公钥写在 `mygo.json` 的 `updates.publicKey`; 私钥保存在仓库外 (换机器后已移到别处, 不在仓库内), 正式发布时由 CI 以 `MYGO_UPDATER_PRIVATE_KEY` secret 传入. 应用内自动更新只信任该私钥签名的清单, 丢失私钥会让已安装应用无法更新. 轮换或换机器: `go tool mygo keygen -o <目录>` 生成新密钥对, 把公钥写进 `mygo.json`, 私钥更新为仓库 secret. `MYGO_UPDATER_PRIVATE_KEY` 对本地构建是可选的: 不设它时 `mygo build` 只出 exe / 包 (Linux 的 tar.gz 归档无论如何都会写出, 只是未签名, 没有清单与 delta), 设了它才会额外产出签名更新包、增量包和 `update-<platform>.json` (日常构建与实测都不需要).

**CI.** 规则与"保持绿色"的要求见 AGENTS.md 的"CI 与发布". 本机相关: 本仓库和上游都是公开仓库, Actions 分钟数免费, 纯文档改动会跳过 CI; 正式发布走 `release.yml`, 需要仓库 secret `MYGO_UPDATER_PRIVATE_KEY` (见 [.github/RELEASING.md](../.github/RELEASING.md)). 现状: `ci.yml` 的构建矩阵与 `release.yml` 都构建 `windows/amd64` 与 `linux/amd64`, Linux 产物 (deb、tar.gz、install.sh) 随 CI 产物、beta 与正式 Release 一起交付.

**安全与文案.** 不提交任何密钥、用户可见文案中英双语齐全并重新生成 catalog: 规则见 AGENTS.md 的"硬性约束". 构建产物 (`/build/`, `/dist/`, `.mygo/` 等) 已在 .gitignore, 输出到仓库外或用 `-o` 指定即可, 不会弄脏工作区.
