FROM golang:1.22-alpine AS builder
WORKDIR /app
COPY go.mod go.sum* ./
RUN go mod download
COPY cmd/ ./cmd/
RUN CGO_ENABLED=0 GOOS=linux go build -o /ssd-tbw-monitor ./cmd/server

FROM alpine:3.20
RUN apk add --no-cache smartmontools tzdata
ENV TZ=Asia/Jakarta
WORKDIR /app
COPY --from=builder /ssd-tbw-monitor /app/ssd-tbw-monitor
CMD ["/app/ssd-tbw-monitor"]
