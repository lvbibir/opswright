# 本地开发指南 (WSL2, 仅 Windows 客户端)

本 fork (`lvbibir/opswright`) 在 WSL2 中开发, 只交付 Windows 客户端, 上游 `Licoy/sshyard` 保留为 `upstream` 远程用于跟进. 本文只写本机的环境与操作流程; 仓库规则 (测试范围、文案语言、代码风格等) 以 [AGENTS.md](../AGENTS.md) 为准.

## 环境现状

| 项 | 值 |
| --- | --- |
| Go | go1.27.4, 官方 tarball 安装于 `/usr/local/go` (go.mod 最低要求 1.27.3) |
| PATH | `/etc/profile.d/golang.sh`, 新开终端自动生效 |
| 依赖缓存 | `/root/go/pkg/mod` (GOPATH 默认 `/root/go`) |
| Git 远程 | `origin` = `lvbibir/opswright` (推送目标), `upstream` = `Licoy/sshyard` (跟进上游) |
| Windows 侧 | `/mnt/c/Users/lvbibir`, WSL interop 已启用 (可从 WSL 直接运行 .exe) |

不需要在 Windows 侧装 Go 或任何 C 工具链: 项目纯 Go、无 cgo, 在 WSL 里交叉编译即可.

## 从零安装 (换机器备忘)

```sh
V=go1.27.4
curl -fL -o /tmp/$V.linux-amd64.tar.gz "https://go.dev/dl/$V.linux-amd64.tar.gz"
sha256sum /tmp/$V.linux-amd64.tar.gz   # 与官网 https://go.dev/dl/ 公布的校验值比对
sudo rm -rf /usr/local/go
sudo tar -C /usr/local -xzf /tmp/$V.linux-amd64.tar.gz
sudo tee /etc/profile.d/golang.sh >/dev/null <<'EOF'
export PATH="/usr/local/go/bin:$HOME/go/bin:$PATH"
EOF
# 卸载: sudo rm -rf /usr/local/go /etc/profile.d/golang.sh ~/go
```

## 日常开发循环

```sh
cd /root/opswright  # 本机克隆目录

# 1. 首次或 go.mod / go.sum 变更后拉依赖 (约 11 秒)
go mod download

# 2. 逻辑测试 —— 无头运行, 只跑改动涉及的包 (范围规则见 AGENTS.md)
go test -race -count=1 ./internal/session/...                   # 换成本次改动的包
go test -race -count=1 ./internal/app -run '^TestAddHostFlow$'  # 单个用例示例

# 3. 出 Windows 版 (约 20 秒), 直接出到桌面, 构建完双击就能测
#    构建前会自动重新生成 locales catalog; 日常构建不需要签名私钥 (见"注意事项")
go tool mygo build -platform windows/amd64 -o /mnt/c/Users/lvbibir/Desktop
# 产物: /mnt/c/Users/lvbibir/Desktop/windows-amd64/Opswright.exe (GUI 子系统, 无控制台窗口)
# Windows 双击运行; 或 WSL 里直接执行 /mnt/c/Users/lvbibir/Desktop/windows-amd64/Opswright.exe

# 4. 改了 locales/*.json 后重新生成 catalog (生成结果要一起提交)
GOFLAGS=-mod=mod go run github.com/egoist/mygo/cmd/mygo generate
```

提交前的检查同 AGENTS.md 的"测试与检查": `gofmt` 保持改动文件格式, `go vet` 只限定改动包, 测试只跑相关用例.

## 本地测试用假服务器

```sh
# SSH 服务器: 支持密码/公钥认证、PTY、sftp、端口转发
go run ./cmd/devsshd -addr 127.0.0.1:2222 -user demo -password demo -root /tmp/remote
# 客户端里添加主机 127.0.0.1:2222, 用户 demo, 密码 demo

# HTTP/SOCKS5 代理 (测代理与动态转发)
go run ./cmd/devproxy -addr 127.0.0.1:3128
```

## 双平台验证 (Linux 无头 + Windows 实测)

纯逻辑测试在 WSL 里以 Linux 跑就够了. 需要确认某个包在 Windows 上的行为时, 不必等 CI:
把该包的测试交叉编译成 Windows 可执行文件, 再用 WSL interop 直接运行, 几秒即可拿到与 CI
一致的结果 (本机 interop 已启用, 见"环境现状").

```sh
# 1. 交叉编译要验证的包的 Windows 测试二进制, 输出到仓库外的临时目录
D=/mnt/c/Users/lvbibir/opswright-verify   # 任意临时目录, 不要放进仓库
mkdir -p "$D"
GOOS=windows GOARCH=amd64 go test -c -o "$D/pkg.test.exe" ./internal/<包名>

# 2. 用绝对路径运行 (WSL 里可直接执行 .exe)
cd /tmp && "$D/pkg.test.exe" -test.count=1 -test.v

# 3. 验证完, 必须删除临时产物
rm -rf "$D"
```

要点:

- **必须用绝对路径运行.** Windows 拒绝执行相对于当前目录的程序; 若测试内部用
  `exec.Command(os.Args[0])` 起子进程, 要让它拿到绝对路径, 经 `cmd.exe` 启动:
  `/mnt/c/Windows/System32/cmd.exe /c 'C:\...\pkg.test.exe -test.run TestX'`.
- `go test -c` 交叉编译不需要 cgo, 也不写仓库内文件.
- 只跑要验证的包或用例, 不重复 Linux 全量测试.
- 产物一律写到仓库外; **验证结束必须 `rm -rf` 掉**, 不在工作区、`/mnt/c` 用户目录留下
  任何临时文件 (测试二进制、生成目录等).
- 交叉编译的测试二进制只覆盖逻辑; Windows 专属运行时行为仍要在 Windows 上跑真正的
  exe 实测 (边界见"注意事项"的"测试的边界", 步骤见下一节).

## 在 Windows 上实测正在运行的便携版

只有 Windows 能确认的运行时行为, 以及经真实主机 / 堡垒机的端到端流程, 都要跑真正的 exe
(行为清单见"注意事项"的"测试的边界"). 本机的 Opswright 是常驻的便携版:

| 项 | 值 |
| --- | --- |
| 位置 | `D:\software\1-portable\Opswright` (数据在其下的 `opswright_data`, 备份在 `opswright_bak`) |
| 单实例 | `mygo.App.RequestSingleInstanceLock`: 不能再起第二个实例, 新启动只会唤起已在运行的那个 |

**关键: 要换掉测试对象, 只能先退出正在运行的实例.** 不能并行起第二个实例做对比, 也不用
`OPSWRIGHT_DATA_DIR` 另起一份数据来绕开. 退出会断开当前全部终端会话与 AI/MCP 会话, 动手前
先确认无人正在用.

```sh
# 0. 先确认正在运行的 exe 是哪一个 (未必是刚构建的那个目录)
/mnt/c/Windows/System32/WindowsPowerShell/v1.0/powershell.exe -NoProfile \
  -Command "Get-Process Opswright | Select-Object -ExpandProperty Path"

# 1. 出 Windows 版 (同"日常开发循环", 签名私钥可选)
go tool mygo build -platform windows/amd64 -o /mnt/c/Users/lvbibir/Desktop

# 2. 优雅退出正在运行的实例 (taskkill 不带 /F 即 WM_CLOSE)
/mnt/c/Windows/System32/taskkill.exe /IM Opswright.exe
sleep 4
/mnt/c/Windows/System32/tasklist.exe | grep -i opswright || echo "已退出"

# 3. 替换 exe (运行中文件被占用, 必须先退出)
cp -f /mnt/c/Users/lvbibir/Desktop/windows-amd64/Opswright.exe \
      /mnt/d/software/1-portable/Opswright/Opswright.exe

# 4. 重启; Start-Process 指定工作目录, 便携版据 exe 同目录的 opswright_data 定位数据
/mnt/c/Windows/System32/WindowsPowerShell/v1.0/powershell.exe -NoProfile \
  -Command "Start-Process -FilePath 'D:\software\1-portable\Opswright\Opswright.exe' -WorkingDirectory 'D:\software\1-portable\Opswright'"
```

**从 WSL 驱动端到端验证.** 应用开启 MCP/Skill 后, 用 curl 打它的本地 API 就能驱动真实主机,
不必手点界面 (令牌与用法见 opswright skill). 重启后本机凭据缓存会静默解锁, 端点几秒内就绪;
轮询到 200 再测:

```sh
B=<MCP 令牌>; API=http://<监听地址>:<端口>/api/v1
until [ "$(curl -sS -m 5 -o /dev/null -w '%{http_code}' -X POST $API/list_hosts \
          -H "Authorization: Bearer $B" -H "Content-Type: application/json" -d '{}')" = 200 ]; do sleep 3; done
curl -sS -X POST $API/connect     -H "Authorization: Bearer $B" -H "Content-Type: application/json" -d '{"host_id":"<id>"}'
curl -sS -X POST $API/run_command -H "Authorization: Bearer $B" -H "Content-Type: application/json" -d '{"session_id":"s1","command":"uptime"}'
curl -sS -X POST $API/disconnect  -H "Authorization: Bearer $B" -H "Content-Type: application/json" -d '{"session_id":"s1"}'
```

要点:

- **单实例锁**决定了测试循环是"退出 → 换 exe → 重启", 而不是并跑两个实例.
- 不能用 `OPSWRIGHT_DATA_DIR` 指向另一份数据来隔离测试: 单实例锁与数据目录无关, 仍会撞上
  正在运行的实例.
- 换 exe 直接覆盖, 不做备份: 旧版本可由 git 重建.
- 不要拿 Linux 构建验证 Windows 行为 (同"注意事项"的"测试的边界").

## 注意事项

**测试的边界.** 界面逻辑用 `ui.Tester` 无头驱动, 加上进程内假服务器 (`internal/sshtest`), 绝大多数逻辑与交互都能在 WSL 里测. 只有 Windows 专属的运行时行为 (ConPTY 本地终端、托盘、WSL 发行版探测等) 必须在 Windows 上跑 exe 实测. 不要拿 Linux 构建验证 Windows 行为; 本机有 WSLg, Linux 版 (`go run .`) 可用于快速冒烟, 但不代表 Windows 上的样子.

**数据目录隔离.**

- exe 默认把数据写到 Windows 用户配置目录 (`%APPDATA%\Opswright`), 与上游原版 (`%APPDATA%\SSHYard`) 互不影响.
- 便携模式: 在 exe 同目录放一个空的 `opswright_data` 文件夹 (Windows 与 Linux 都支持), 数据、缓存、日志就都留在那里; 删掉文件夹即回到默认目录.
- 或设环境变量 `OPSWRIGHT_DATA_DIR` (如 PowerShell: `$env:OPSWRIGHT_DATA_DIR = 'D:\dev\opswright-data'`), 设置后不再启用便携逻辑.

**安装器与更新.**

- 默认跳过 setup.exe 安装器 (构建日志有 "install NSIS" 提示): 需要时 `sudo apt install nsis` 再构建; 自用直接跑 exe, 不必装.
- 本 fork 使用自有的更新签名密钥对 (Ed25519). 公钥写在 `mygo.json` 的 `updates.publicKey`; 私钥保存在仓库外 (本机为 `/root/opswright-signing/mygo-update.key`), 正式发布时由 CI 以 `MYGO_UPDATER_PRIVATE_KEY` secret 传入. 应用内自动更新只信任该私钥签名的清单, 丢失私钥会让已安装应用无法更新. 轮换或换机器: `go tool mygo keygen -o <目录>` 生成新密钥对, 把公钥写进 `mygo.json`, 私钥更新为仓库 secret. `MYGO_UPDATER_PRIVATE_KEY` 对本地构建是可选的: 不设它时 `mygo build` 只出 exe, 设了它才会额外产出签名更新包、增量包和 `update-<platform>.json` (日常构建与实测都不需要).

**上游同步.** 保持 fork 的改动少而集中 (品牌、配置、必要精简), 便于合并:

```sh
git fetch upstream
git merge upstream/main   # 或 git rebase upstream/main
```

提交信息遵循 AGENTS.md 的 conventional commits 约定 (与上游一致).

**CI.** 规则与"保持绿色"的要求见 AGENTS.md 的"CI 与发布". 本机相关: 上游是私有仓库, 在 fork 上跑 Actions 消耗自己的分钟数, 纯文档改动会跳过 CI; 正式发布走 `release.yml`, 需要仓库 secret `MYGO_UPDATER_PRIVATE_KEY` (见 [.github/RELEASING.md](../.github/RELEASING.md)).

**安全与文案.** 不提交任何密钥、用户可见文案中英双语齐全并重新生成 catalog: 规则见 AGENTS.md 的"硬性约束". 构建产物 (`/build/`, `/dist/`, `.mygo/` 等) 已在 .gitignore, 输出到仓库外或用 `-o` 指定即可, 不会弄脏工作区.
