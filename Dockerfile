FROM golang:1.25-alpine AS builder
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY *.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/dict .

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app

COPY --from=builder /out/dict /usr/local/bin/dict

ENV DB_PATH=/app/data/dictionary.db
VOLUME ["/app/data"]

ENTRYPOINT ["dict"]
CMD ["bot"]
