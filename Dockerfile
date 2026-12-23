FROM --platform=$BUILDPLATFORM golang:1.27 AS build
ARG TARGETOS TARGETARCH VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags "-s -w -X github.com/albardoo02/klados/cli.version=$VERSION" -o /out/klados ./cmd/klados
RUN mkdir -p /out/data

# シェルもパッケージ管理も入っていない土台。CA 証明書とタイムゾーンの情報は含まれる
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/klados /klados
COPY --from=build --chown=65532:65532 /out/data /data
# 既定のデータ置き場（-data data）が /data になる
WORKDIR /
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["/klados"]
CMD ["serve"]
