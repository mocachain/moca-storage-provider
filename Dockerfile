FROM golang:1.26.12-trixie@sha256:b2c8c53becd3d01a624909c470eb30447fd04bbdd6785b24dfc6ec9842f73045 AS builder

ENV CGO_CFLAGS="-O -D__BLST_PORTABLE__"
ENV CGO_CFLAGS_ALLOW="-O -D__BLST_PORTABLE__"

ENV GOPROXY=https://proxy.golang.org,direct

ARG GITHUB_TOKEN
RUN git config --global url."https://${GITHUB_TOKEN}:@github.com/".insteadOf "https://github.com/"

WORKDIR /workspace

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

COPY . .
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go mod tidy && make build


FROM golang:1.26.12-trixie@sha256:b2c8c53becd3d01a624909c470eb30447fd04bbdd6785b24dfc6ec9842f73045

WORKDIR /app

RUN apt-get update && apt-get install -y jq mariadb-client

COPY --from=builder /workspace/build/moca-sp /usr/bin/moca-sp

CMD ["moca-sp"]
