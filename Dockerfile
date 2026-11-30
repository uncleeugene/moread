# Build
FROM golang:1.25-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=0.3.0
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.Version=${VERSION}" -o /moread .

# Run
FROM alpine:latest
RUN apk --no-cache add ca-certificates tzdata && adduser -D -u 1000 ftn
COPY --from=builder /moread /usr/local/bin/moread
USER ftn
EXPOSE 8090
ENV MOREAD_CONFIG=/config/moread.yaml
ENTRYPOINT ["moread"]
