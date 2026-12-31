FROM golang:1.27.5-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 go build -trimpath -o /server ./cmd/server

FROM alpine:3.25.1
WORKDIR /app
COPY --from=build /server /app/server
COPY config/advertiser_mock.yaml config/advertiser_mock.yaml
USER 65532:65532
ENTRYPOINT ["/app/server"]
