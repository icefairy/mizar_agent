# Mizar 构建脚本
# 用法：
#   make           本机构建（strip，纯静态，**不内嵌 Zig**）并安装到 /usr/local/bin
#   make build-zig 本机构建 + 内嵌本机平台的 Zig 工具链（体积 +55 MB，离线可用 /zig）
#   make debug     本机构建（带调试信息，未 strip）
#   make test      全量测试
#   make release   默认发布：只 build 两个最常用平台（linux/amd64 + windows/amd64），strip 纯静态
#                  默认**不内嵌 Zig**（ZIG=0）；需要带 Zig 版本传 ZIG=1（GitHub Actions 就这么出包）
#                  到 dist/，随后自动打成带版本号的 tgz 放 /data/store/softs/mizar，
#                  每个平台仅保留最新两个版本（清理逻辑见 release-tgz 目标）。
#                  arm64 / win7 99% 用不上，已拆成独立按需任务，详见下方。
#   make release-arm64           按需单独构建 linux/arm64 + 打 tgz
#   make release-windows-win7    按需单独构建 Win7 兼容版 + 打 tgz
#                                **只在用户明确要 Win7 版本时才跑**，常规发版不带它
#   make release-windows-both    同时出两份 Windows（win10-native + win7-compat），同样只在明确要求时用
#   make release-xz 默认两平台构建 + xz 压缩（发布上传用，体积减少 40%+）
#   make upx       对 dist/ 现有产物补 UPX 压缩（常规发布已自动做 base 版，此目标用于补压/补装）
#   make clean     清理 dist/
#
# 发布策略：默认只 strip（-s -w + -trimpath）；**base 版（ZIG=0，不带 Zig）默认 UPX 压缩**
# （71MB → ~24MB，冷启动多 ~300ms 可接受），full 版（ZIG=1，带 Zig）默认不压（可 UPX=0/1 覆盖）。
# 上传到 GitHub 的资产一律再走 xz 压缩（release-xz / CI），UPX 与 xz 叠加后
# base 版 xz 后约 15MB 级，full 版约 70MB 级。
#
# 静态编译策略：项目无真实 import "C"，强制 CGO_ENABLED=0 产出纯静态二进制，
# 不依赖宿主 GLIBC，可跨发行版部署（解决 CentOS 7 / glibc 2.17 报
# "GLIBC_2.32 not found"、Alibaba Cloud Linux 等老 GLIBC 系统的问题）。
# GOAMD64=v1 限定 x86-64 基线指令集，兼容老 CPU（避免 SIGILL）。
# ⚠ 发布必须走 make release，勿手工 go build（手工易漏 CGO_ENABLED=0 导致动态链接）。
# 如需临时回到动态编译用 make dynamic。

BINARY  := mizar
PKG     := ./cmd/mizar
# 发布产物打包目录（tgz 归档存放处，每个平台/架构仅保留最新两个版本）
# 可用环境变量覆盖（CI 上该路径不存在且不可写，会自动跳过 tgz 打包）。
SFT_DIR ?= /data/store/softs/mizar
# 版本号取自 cmd/mizar/main.go 的 `var version = "vX.Y.Z"`
VERSION := $(shell sed -n 's/^var version = "\(.*\)"/\1/p' cmd/mizar/main.go)
LDFLAGS := -s -w
TRIM    := -trimpath
GOENV   := CGO_ENABLED=0 GOAMD64=v1
# 是否把 Zig 工具链 go:embed 进发布产物：
#   0（默认）—— 本地/常规发布不带 Zig（常用机器上该释放的早已释放，没必要每个包都背 50MB+）
#   1        —— 按平台内嵌对应归档（GitHub Actions 出的就是这份，目标机 /zig init 可离线释放）
# 用法: make release ZIG=1
ZIG ?= 0
ZIG_ON := $(filter 1,$(ZIG))
zig_sel = $(if $(ZIG_ON),$(1),none)
# UPX 压缩开关：base 版（ZIG=0）默认开启（71MB → ~24MB，冷启动多 ~300ms 可接受）；
# full 版（ZIG=1）默认关闭（Zig 归档压缩收益有限且拖慢构建）。可显式 UPX=0/1 覆盖。
UPX ?= $(if $(ZIG_ON),0,1)
# 对产物跑 upx -1（最快档：与 -9 体积几乎一致，速度快一个量级）；
# UPX!=1 时无声跳过，upx 未安装/压失败时只告警不阻断发布。
upx_compress = @if [ "$(UPX)" = "1" ]; then if command -v upx >/dev/null 2>&1; then \
		echo "  UPX(-1): $(1)" && upx -1 -q $(1) || echo "  ⚠ UPX 压缩 $(1) 失败（保持未压状态继续）"; \
	else echo "  ⚠ upx 未安装，跳过压缩 $(1)（apt install upx-ucl）"; fi; fi

.PHONY: all build debug dynamic test build-zig release release-tgz release-amd64 release-arm64 release-windows release-windows-win7 release-windows-both release-xz release-xz-amd64 release-xz-arm64 release-xz-windows upx clean zig-fetch zig-embed zig-select zig-clean webui-css webui-css-watch icon

all: build

build:
	@scripts/zigdist-select.sh none >/dev/null 2>&1 || true
	$(GOENV) go build -ldflags="$(LDFLAGS)" $(TRIM) -o $(BINARY) $(PKG)
	$(call upx_compress,$(BINARY))
	@install -m 0755 $(BINARY) /usr/local/bin/$(BINARY) && echo "已安装: /usr/local/bin/$(BINARY)"
	@ls -lh $(BINARY) | awk '{print "  体积: "$$5}'

# 本机构建但内嵌**本机平台**的 Zig 工具链（目标机执行 /zig init 可离线释放）。
# 体积约 126 MB（linux/amd64），只在需要"单文件自带 zig"时用。
build-zig:
	@scripts/zigdist-select.sh host
	$(GOENV) go build -ldflags="$(LDFLAGS)" $(TRIM) -o $(BINARY) $(PKG)
	@install -m 0755 $(BINARY) /usr/local/bin/$(BINARY) && echo "已安装: /usr/local/bin/$(BINARY)"
	@ls -lh $(BINARY) | awk '{print "  体积: "$$5}'

# 本机构建（带调试信息，适合 gdb/dlv；静态）
debug:
	CGO_ENABLED=0 go build -o $(BINARY) $(PKG)

# 动态编译（本地调试需要 cgo 时用）
dynamic:
	go build -ldflags="$(LDFLAGS)" $(TRIM) -o $(BINARY) $(PKG)

test:
	go test ./... -count=1

# WebUI 的 Tailwind CSS（dev-time 生成，产物 internal/server/webui/tailwind.css 入库，运行时不需要 node）。
# 改了 index.html/app.js 里用到的 Tailwind class 后重跑一次；首次需先 `cd tools/webui-css && npm install`。
webui-css:
	cd tools/webui-css && npm run build
webui-css-watch:
	cd tools/webui-css && npm run watch

# Windows 图标 + 应用清单：docs/logo.svg → docs/logo.ico → cmd/mizar/rsrc_windows_amd64.syso。
# 两个产物都入库（syso 由 Go 在 GOOS=windows 时自动链接），只有换图标/改清单时才重跑。
# 前置：python3 + Pillow、Chrome/Chromium（headless 渲染 SVG）、go run rsrc（首次会下载模块）。
icon:
	python3 scripts/gen_logo_ico.py
	go run github.com/akavel/rsrc@v0.10.2 -manifest cmd/mizar/mizar.exe.manifest -ico docs/logo.ico -arch amd64 -o cmd/mizar/rsrc_windows_amd64.syso
	@ls -l docs/logo.ico cmd/mizar/rsrc_windows_amd64.syso

# 默认发布：两平台（linux/amd64 + windows/amd64）strip 构建，纯静态可跨发行版部署
#
# Zig 归档按架构分别内嵌：linux/amd64 只嵌 x86_64-linux，linux/arm64 只嵌
# aarch64-linux，windows/amd64 只嵌 x86_64-windows——每个二进制只带自己那份。
# go:embed all:zigdist 是「目录级」的，无法按 GOARCH 条件排除，
# 所以用 scripts/zigdist-select.sh 在每个二进制构建前重排目录内容。
# 归档不在 ~/.cache/zig 时自动跳过内嵌（二进制照常产出，/zig 会提示未内嵌）。
release:
	@mkdir -p dist
	@echo ">>> linux/amd64$(if $(ZIG_ON),（内嵌 x86_64-linux Zig）,（不内嵌 Zig）)"
	@scripts/zigdist-select.sh $(call zig_sel,x86_64-linux) || true
	GOOS=linux   GOARCH=amd64 $(GOENV) go build -ldflags="$(LDFLAGS)" $(TRIM) -o dist/$(BINARY)-linux-amd64 $(PKG)
	$(call upx_compress,dist/$(BINARY)-linux-amd64)
	@echo ">>> windows/amd64$(if $(ZIG_ON),（内嵌 x86_64-windows Zig）,（不内嵌 Zig）)"
	@scripts/zigdist-select.sh $(call zig_sel,x86_64-windows) || true
	GOOS=windows GOARCH=amd64 $(GOENV) go build -ldflags="$(LDFLAGS) -X main.buildTag=win10-native" $(TRIM) -o dist/$(BINARY)-windows-amd64.exe $(PKG)
	$(call upx_compress,dist/$(BINARY)-windows-amd64.exe)
	@scripts/zigdist-select.sh none >/dev/null 2>&1 || true
	@echo "--- dist/ ---"
	@ls -lh dist/ | awk '{print $$5, $$9}'
	@$(MAKE) --no-print-directory release-tgz

# ---- 把 dist/ 下指定产物打成带版本号的 tgz，放进 $(SFT_DIR)，每平台只留最新两版 ----
# 命名: mizar_v<版本>-<平台-架构>[-.exe].tgz  例如 mizar_v0.8.12-linux-arm64.tgz
# 平台键：linux-amd64 / windows-amd64.exe（默认 release）；
#         linux-arm64 / win7.exe（独立按需任务用 TARBALL_KEYS=... 覆盖，只打/清自己那份）。
# 清理策略：只对传入的键按版本号升序排列，仅保留最后两个（最新两版），更旧的删除。
RELEASE_KEYS := linux-amd64 windows-amd64.exe
TARBALL_KEYS ?= $(RELEASE_KEYS)
release-tgz:
	@if ! mkdir -p "$(SFT_DIR)" 2>/dev/null; then \
		echo "  ⚠ 无法创建 $(SFT_DIR)（只读/不存在），跳过 tgz 打包"; exit 0; \
	fi; \
	[ -n "$(VERSION)" ] || { echo "!! 无法从 cmd/mizar/main.go 解析版本号"; exit 1; }; \
	for key in $(TARBALL_KEYS); do \
		src="dist/$(BINARY)-$$key"; \
		[ -f "$$src" ] || continue; \
		out="$(SFT_DIR)/$(BINARY)_$(VERSION)-$${key}.tgz"; \
		tar -czf "$$out" -C dist "$$(basename $$src)"; \
		printf "  打包 %-40s %5s MB\n" "$$(basename $$out)" $$(( $$(stat -c %s "$$out") / 1048576 )); \
	done; \
	echo "--- 清理旧版本（每个平台/架构仅保留最新两个）---"; \
	for key in $(TARBALL_KEYS); do \
		old=$$(ls -1 "$(SFT_DIR)/$(BINARY)_"*"-$${key}.tgz" 2>/dev/null | sort -V | head -n -2); \
		if [ -n "$$old" ]; then echo "$$old" | while read -r f; do echo "  删除 $$(basename "$$f")"; rm -f "$$f"; done; fi; \
	done; \
	echo "--- $(SFT_DIR) ---"; \
	ls -1 "$(SFT_DIR)"/*.tgz 2>/dev/null | xargs -r -n1 basename

# 单平台发布：只编 linux/amd64 或 linux/arm64，各自内嵌对应 Zig。
# 用法: make release-amd64 / make release-arm64
release-amd64:
	@mkdir -p dist
	@scripts/zigdist-select.sh $(call zig_sel,x86_64-linux) || true
	GOOS=linux GOARCH=amd64 $(GOENV) go build -ldflags="$(LDFLAGS)" $(TRIM) -o dist/$(BINARY)-linux-amd64 $(PKG)
	$(call upx_compress,dist/$(BINARY)-linux-amd64)
	@ls -lh dist/$(BINARY)-linux-amd64 | awk '{print $$5, $$9}'

release-arm64:
	@mkdir -p dist
	@scripts/zigdist-select.sh $(call zig_sel,aarch64-linux) || true
	GOOS=linux GOARCH=arm64 $(GOENV) go build -ldflags="$(LDFLAGS)" $(TRIM) -o dist/$(BINARY)-linux-arm64 $(PKG)
	$(call upx_compress,dist/$(BINARY)-linux-arm64)
	@scripts/zigdist-select.sh none >/dev/null 2>&1 || true
	@$(MAKE) --no-print-directory release-tgz TARBALL_KEYS=linux-arm64
	@ls -lh dist/$(BINARY)-linux-arm64 | awk '{print $$5, $$9}'

# 官方 SDK 编 Windows 产物 —— 目标是 Win8.1/10/11（Go 1.21+ 官方最低要求 Win10，
# 但 Win8.1 也能跑；Win7 必须用下面的 release-windows-win7 产物）。
# -X main.buildTag=win10-native 让 -version 自报家门，避免现场装错包。
release-windows:
	@mkdir -p dist
	@scripts/zigdist-select.sh $(call zig_sel,x86_64-windows) || true
	GOOS=windows GOARCH=amd64 $(GOENV) go build -ldflags="$(LDFLAGS) -X main.buildTag=win10-native" $(TRIM) -o dist/$(BINARY)-windows-amd64.exe $(PKG)
	$(call upx_compress,dist/$(BINARY)-windows-amd64.exe)
	@scripts/zigdist-select.sh none >/dev/null 2>&1 || true
	@$(MAKE) --no-print-directory release-tgz TARBALL_KEYS=windows-amd64.exe
	@ls -lh dist/$(BINARY)-windows-amd64.exe | awk '{print $$5, $$9}'

# Windows 7 / Server 2008 R2 专用：官方 Go 1.21+ 产物在 Win7 上启动即崩
# （runtime 用 ProcessPrng + PEB 长路径，二者都在 main 之前跑）。
# 这里改用打过 go-win7 补丁的 Go SDK 编译，业务代码零改动。
# 详见 third_party/go-win7/README.md 与 scripts/build-win7.sh。
release-windows-win7:
	@HOME="$${HOME:-/root}" ZIG=$(ZIG) UPX=$(UPX) scripts/build-win7.sh
	@$(MAKE) --no-print-directory release-tgz TARBALL_KEYS=win7.exe

# 一次出两份 Windows 产物（内网同时有 Win7 和 Win10 机器时用这个）。
# 两份差异只在「构建所用的 Go SDK」，业务代码完全一致；-version 会显示构建标识：
#   mizar vX.Y.Z (win10-native)  ← dist/mizar-windows-amd64.exe
#   mizar vX.Y.Z (win7-compat)   ← dist/mizar-win7.exe
# 分发口径：Win8.1/10/11 用前者，Win7 SP1 / Server 2008 R2 用后者。
release-windows-both: release-windows release-windows-win7
	@echo
	@echo "=== Windows 双产物（部署前请核对 build 标识）==="
	@for f in dist/$(BINARY)-windows-amd64.exe dist/$(BINARY)-win7.exe; do \
		[ -f "$$f" ] || continue; \
		printf "  %-34s %6s MB\n" "$$(basename $$f)" $$(( $$(stat -c %s "$$f") / 1048576 )); \
	done
	@echo "  Win8.1/10/11 → $(BINARY)-windows-amd64.exe (win10-native)"
	@echo "  Win7 SP1     → $(BINARY)-win7.exe          (win7-compat)"
	@echo "  核对: 各自运行 -version，括号里应显示对应 build 标识" 

# release + UPX 压缩（显式三平台，避免误压 .upx 临时文件）
# 注意：dist/mizar-win7.exe 只有跑过 release-windows-win7/both 才存在，
# 循环里 `[ -f ] || continue` 会自动跳过；存在则一并压缩。
UPX_TARGETS := dist/$(BINARY)-linux-amd64 dist/$(BINARY)-linux-arm64 dist/$(BINARY)-windows-amd64.exe dist/$(BINARY)-win7.exe
upx: release
	@command -v upx >/dev/null 2>&1 || { echo "upx 未安装，先执行: apt install upx-ucl"; exit 1; }
	@for f in $(UPX_TARGETS); do \
		[ -f "$$f" ] || continue; \
		if upx -t "$$f" >/dev/null 2>&1; then echo "  UPX: $$f (已压缩，跳过)"; \
		else upx -1 -q "$$f" | tail -1; fi; \
	done
	@echo "--- 压缩后 ---"
	@ls -lh dist/ | awk '{print $$5, $$9}'

clean:
	rm -rf dist $(BINARY)

# ---- release + xz 压缩（发布上传用）----
# 为什么要压缩：内嵌 Zig 工具链后未压缩产物 126/119/168 MB，本地上传到
# GitHub 的链路很容易被重置或触发「60 秒无数据」超时。xz -6 压到约 74/68/110 MB，
# 传输量减少 40%+，成功率高得多。
# 用法: make release-xz            （三平台）
#       make release-xz-arm64     （只 arm64）
release-xz: release
	@for f in $(UPX_TARGETS); do \
		[ -f "$$f" ] || continue; \
		xz -T0 -6 -k -f "$$f" && \
		printf "  %-28s %5s MB -> %5s MB\n" "$$(basename $$f)" \
			$$(( $$(stat -c %s "$$f") / 1048576 )) \
			$$(( $$(stat -c %s "$$f.xz") / 1048576 )); \
	done
	@echo "--- dist/ ---"
	@ls -lh dist/*.xz | awk '{print $$5, $$9}'

release-xz-arm64: release-arm64
	@xz -T0 -6 -k -f dist/$(BINARY)-linux-arm64 && ls -lh dist/$(BINARY)-linux-arm64.xz | awk '{print $$5, $$9}'

release-xz-amd64: release-amd64
	@xz -T0 -6 -k -f dist/$(BINARY)-linux-amd64 && ls -lh dist/$(BINARY)-linux-amd64.xz | awk '{print $$5, $$9}'

# 只压已存在的 Windows 产物；win7.exe 不在这里构建（要它就单独 make release-windows-win7）。
release-xz-windows: release-windows
	@for f in dist/$(BINARY)-windows-amd64.exe dist/$(BINARY)-win7.exe; do \
		[ -f "$$f" ] || continue; \
		xz -T0 -6 -k -f "$$f" && \
		printf "  %-28s %5s MB -> %5s MB\n" "$$(basename $$f)" \
			$$(( $$(stat -c %s "$$f") / 1048576 )) \
			$$(( $$(stat -c %s "$$f.xz") / 1048576 )); \
	done
	@ls -lh dist/*.xz | awk '{print $$5, $$9}'

# ---- Zig 工具链（内网现场编译用）----
# 下载官方 Zig 归档到 ~/.cache/zig（优先复用本地缓存，不联网）。
zig-fetch:
	scripts/fetch-zig.sh

# 下载（或复用缓存）并把归档复制到 internal/zigboot/zigdist/，随后 make build
# 会把归档 go:embed 进二进制，目标机执行 /zig init 即可释放工具链。
# 注意：二进制会增大约 55~60 MB；归档目录已被 .gitignore 忽略。
zig-embed:
	scripts/fetch-zig.sh --embed

# 选择哪些平台的归档参与 go:embed（默认把已下载的全放进去）。
# 用法: make zig-select PLAT=x86_64-linux   /  PLAT=aarch64-linux  /  PLAT=none  /  PLAT=all
zig-select:
	scripts/zigdist-select.sh $(or $(PLAT),all)

# 清理本地下载缓存与运行时释放目录。
zig-clean:
	scripts/fetch-zig.sh --clean
