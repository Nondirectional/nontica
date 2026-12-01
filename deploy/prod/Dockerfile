# deploy/prod/Dockerfile — nontica 生产镜像（alpine + 两个静态二进制）。
#
# 策略：COPY-only。二进制在本地交叉编译（CGO_ENABLED=0 GOOS=linux GOARCH=amd64，
# 由 scripts/deploy.sh / make deploy 完成），rsync 上传到服务器 /opt/nontica/bin/ ——
# 服务器上只做秒级 COPY 构建，2C 小机零编译负载（服务器上没有 Go 工具链，也没有 git）。
#
# 构建上下文是服务器上的 /opt/nontica/（不是仓库里的 deploy/prod/）：
#   Dockerfile、docker-compose.prod.yml 与 bin/{nontica-server,nontica-migrate} 同级。
# 基础镜像用 alpine：体积 ~8MB，且自带 busybox wget —— docker-compose.prod.yml 的
# server healthcheck（wget /api/health）依赖它。版本 ≥3.22：3.21 支持窗口 ~2026-11/12
# 到期，3.22 仍自带 busybox wget。

FROM alpine:3.22

COPY bin/nontica-server /nontica-server
COPY bin/nontica-migrate /nontica-migrate

# server 是镜像默认入口；migrate 服务在 compose 里用 command 覆盖为 /nontica-migrate。
CMD ["/nontica-server"]
