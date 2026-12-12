.PHONY: build ui-dist run dev test vet clean check-ui check-ui-fresh help \
       docker-build docker-up docker-down docker-logs docker-ps docker-clean docker-rm e2e \
       backup golden-check demo-db demo-run manual-shots test-web

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

# 构建 UI 并复制进 server 的嵌入目录
ui-dist:
	cd web && npm ci --silent && npm run build
	rm -rf server/web/dist/assets && cp -r web/dist/. server/web/dist/
	# 记下这次构建对应的前端源码指纹，供 check-ui-fresh 判断产物是否过期。
	# 用内容指纹而不是 mtime：git 操作会重写时间戳，mtime 判据会在切分支后误报。
	./scripts/check-ui-fresh.sh --stamp || true

# 单二进制构建（默认 SQLite，纯 Go 驱动无 cgo）
# 构建后核验产物链路（dist 自洽 + 二进制含同名资产 + 与 UI 构建一致），拦住白屏三形态
#
# check-ui-fresh 放在**依赖**里而不是构建之后：embed 发生在编译期，
# 先编译再报「前端是旧的」会留下一个构建失败但二进制是旧前端的现场。
build: check-ui-fresh
	CGO_ENABLED=0 go build -ldflags "-X main.version=$(VERSION)" -o dist/openrunner ./server/cmd/openrunner-server
	./scripts/check-bundle.sh server/web/dist dist/openrunner

# 启动（需要事先 make ui-dist 过；缺前端产物时会提示）
run: build check-ui
	./dist/openrunner --addr :8080 --data ./data

# 首次/完整运行：先构建前端再启动
dev: ui-dist build
	./dist/openrunner --addr :8080 --data ./data


# 演示库（手册截图用）：**结构真实、数值全假**，默认跨 8 年。
# 真实库是本人训练史，不能拿去当手册配图；空库又渲染不出有意义的图表。
# --today 固定"今天"，同一 --seed 产出完全相同的库，截图可复现。
DEMO_DIR  ?= /tmp/openrunner-demo
DEMO_YEARS ?= 8
demo-db: build
	@rm -rf $(DEMO_DIR)
	cd server && go run ./cmd/openrunner-demo --data $(DEMO_DIR) --years $(DEMO_YEARS) \
	  --copy-races ./data/openrunner.db > /tmp/openrunner-demo-token.txt 2>/dev/null
	@echo "演示库已生成：$(DEMO_DIR)"
	@echo "TOKEN 见 /tmp/openrunner-demo-token.txt"

demo-run: demo-db
	TZ=Asia/Shanghai ./dist/openrunner --addr :18090 --data $(DEMO_DIR)

# 重生成手册截图：自己生成演示库、起隔离实例、抓图、收尾（见脚本内注释）
manual-shots: ui-dist build
	./scripts/manual-shots.sh

# 自检：前端源码是否比构建产物新（改了 web/ 却只跑 make build 的坑）
check-ui-fresh:
	./scripts/check-ui-fresh.sh

# 自检：嵌入的前端产物是否存在
check-ui:
	@if [ ! -s server/web/dist/index.html ]; then \
		echo "⚠️  server/web/dist 为空 —— 先执行 'make ui-dist' 构建前端（否则页面空白）"; \
		exit 1; \
	fi

help:
	@echo "openrunner 常用命令："
	@echo "  make dev           首次运行：构建前端 + 后端，然后启动（推荐）"
	@echo "  make ui-dist       仅构建前端并复制到 server/web/dist"
	@echo "  make build         仅构建 Go 单二进制 -> dist/openrunner（前端源码更新时会拒绝）"
	@echo "  make run           启动（要求已 make ui-dist）"
	@echo "  make test          运行 core、server 与 web 单测 + vet"
	@echo "  make clean         删除 dist/ 与 data/"
	@echo "  make e2e           前端冒烟测试（自起隔离实例，五页面 + 无 JS 错误）"
	@echo "  make backup        备份仓库 + 数据库快照到第二块盘，并验证可恢复"
	@echo "  make golden-check  金标准对照：独立 Python 实现 vs Go 生产路径的训练负荷"
	@echo ""
	@echo "Docker（默认走国内镜像代理，直连 Docker Hub 传 REGISTRY=docker.io/library）："
	@echo "  make docker-build  构建镜像 $(TAG)（先经代理预拉基础镜像）"
	@echo "  make docker-up     compose 起服务（含 TZ/同步间隔，数据在卷 openrunner-data）"
	@echo "  make docker-ps     查看容器状态与健康检查"
	@echo "  make docker-logs   跟踪日志"
	@echo "  make ref-test      参照实现自测（纯 python，秒级）"
	@echo "  make golden-check  金标准对照（先自动跑 ref-test）"
	@echo "  make docker-down   停止（保留数据卷）"
	@echo "  make docker-rm     删除本地镜像（不动数据）"
	@echo "  make docker-clean  停止并删除数据卷 —— 需加 CONFIRM=1"

test: ref-test test-web
	cd core && go test ./... && go vet ./...
	go test ./... && go vet ./...

# web 单元测试（vitest）：纯函数回归（配速/时长的进位、单位换算），无需浏览器。
# 挂在 make test 里与 Go 测试同一道闸；只跑 src/ 下 *.test.ts，不碰 e2e/ 的 playwright。
test-web:
	cd web && npx vitest run

# 参照实现（scripts/goldenlib.py）的自测：用解析真值与数学恒等式钉住它自己。
# 没有这一层，「Go 与参照一致」什么都证明不了——两边同错时它也全绿（W'bal 就是这么
# 漏了整整一轮的）。纯 python 标准库，不依赖 Go 任何输出，秒级。
ref-test:
	python3 scripts/test_golden_refs.py

vet:
	cd core && go vet ./...
	go vet ./...

# ---------------- 前端冒烟测试 ----------------
# 测的是生产形态：Go 单二进制内嵌前端产物（白屏事故只有这样才拦得住）。
# 服务由 e2e/global-setup.ts 自起自停，用独立端口 18080 与临时数据目录，
# 不会碰你在 :8080 跑着的实例，也不会读写 ~/.openrunner。
e2e: ui-dist build
	cd web && npx playwright test


# ---------------- 备份与金标准对照 ----------------
# 仓库有 GitHub remote 之后，代码就有异地副本了；数据库仍然只有一份。
# 备份到第二块物理盘，并验证「可恢复」而不只是「文件写下去了」。
backup:
	./scripts/backup.sh

# 用照发表公式独立写的 Python 实现，对照 Go 生产路径算出的训练负荷。
# 单元测试的期望值来自我对公式的理解，同一个误解会同时产生实现和期望值，
# 所以那套测试全绿也证明不了公式对——需要另一份独立实现来对。
# 对照前先跑 ref-test：参照自己错了，对照出来的「一致」没有意义。
golden-check: ref-test
	./scripts/golden-check.sh

# coach 规则引擎对照：Go 周校验 vs running-coach 的 check_week.py（金标准）
coach-check:
	./scripts/coach-check.py

# ---------------- Docker ----------------
# 国内网络默认走镜像代理；直连 Docker Hub 的环境传 REGISTRY=docker.io/library
REGISTRY ?= docker.1ms.run/library
GOPROXY  ?= https://goproxy.cn,direct
TAG      ?= openrunner:latest
TZ       ?= Asia/Shanghai
COMPOSE  ?= docker/docker-compose.yml

# 构建镜像（脚本会先经代理预拉基础镜像 —— BuildKit 不走 daemon mirror，
# 基础镜像不在本地时 build 会卡死在 "load metadata"）
docker-build:
	REGISTRY=$(REGISTRY) GOPROXY=$(GOPROXY) TAG=$(TAG) ./scripts/docker-build.sh

# 起服务（含 TZ / 同步间隔等默认配置）；数据在命名卷 openrunner-data
docker-up:
	cd docker && REGISTRY=$(REGISTRY) GOPROXY=$(GOPROXY) TZ=$(TZ) \
		docker compose up -d --build

docker-down:
	cd docker && docker compose down

docker-ps:
	@docker compose -f $(COMPOSE) ps

docker-logs:
	cd docker && docker compose logs -f

# 删除镜像（不动数据卷）
docker-rm:
	@docker image inspect $(TAG) >/dev/null 2>&1 && docker rmi $(TAG) || echo "无镜像 $(TAG)"

# 停服并删数据卷 —— 会清掉全部活动数据，必须显式确认
docker-clean:
	@if [ "$(CONFIRM)" != "1" ]; then \
		echo "⚠️  docker-clean 会删除数据卷 openrunner-data（全部活动数据，不可恢复）"; \
		echo "    确认请执行： make docker-clean CONFIRM=1"; exit 1; \
	fi
	cd docker && docker compose down --volumes --remove-orphans

clean:
	rm -rf dist data
