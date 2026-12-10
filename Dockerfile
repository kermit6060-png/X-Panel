# build backend (纯 Go SQLite 驱动，CGO_ENABLED=0 零动态依赖静态构建)
FROM golang:1.23-alpine AS server_image

WORKDIR /build

# 仅复制 Go 后端及 main.go //go:embed 所需的静态资源目录
COPY ./go.mod ./go.sum ./main.go ./
COPY ./vendor ./vendor
COPY ./api ./api
COPY ./assets ./assets
COPY ./conf ./conf
COPY ./dist ./dist
COPY ./global ./global
COPY ./initialize ./initialize
COPY ./lang ./lang
COPY ./lib ./lib
COPY ./models ./models
COPY ./router ./router
COPY ./structs ./structs

# 使用 vendored 依赖，不需要联网下载 Go 模块
RUN CGO_ENABLED=0 go build -mod=vendor -trimpath -o xqu-panel \
       -ldflags="-s -w -X sun-panel/global.RUNCODE=release -X sun-panel/global.ISDOCKER=docker" \
       ./main.go


# run_image
FROM alpine:3.21

WORKDIR /app

# Publish the current live web bundle from dist/ so Docker matches localhost:3006.
COPY ./dist /app/web

COPY --from=server_image /build/xqu-panel /app/xqu-panel

# Seed template (db + uploads + conf) shipped with image
COPY ./seed /app/seed

# Entrypoint prepares /data and symlinks /app/{conf,database,uploads,runtime} -> /data/*
COPY ./docker/entrypoint.sh /entrypoint.sh

# 中国国内源（按需取消注释）
# RUN sed -i "s@dl-cdn.alpinelinux.org@mirrors.aliyun.com@g" /etc/apk/repositories

EXPOSE 3006

RUN apk add --no-cache bash ca-certificates su-exec tzdata \
    && chmod +x /app/xqu-panel /entrypoint.sh \
    && test -f /app/xqu-panel \
    && /app/xqu-panel -config \
    && mkdir -p /app/defaults \
    && rm -rf /app/defaults/conf \
    && mv /app/conf /app/defaults/conf

ENTRYPOINT ["/entrypoint.sh"]
CMD ["/app/xqu-panel"]
