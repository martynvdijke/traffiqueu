FROM node:26-alpine AS ts-builder
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci
COPY tsconfig.json ./
COPY build.mjs ./
COPY ts/ ts/
COPY static/css static/css
RUN mkdir -p static/js && node build.mjs

FROM golang:1.27.5-alpine AS builder

RUN apk add --no-cache gcc musl-dev sqlite-dev

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .
COPY --from=ts-builder /app/static/vendor ./static/vendor
COPY --from=ts-builder /app/static/js ./static/js

RUN CGO_ENABLED=1 GOOS=linux go build -o traffiqueu-server .

FROM alpine:latest
RUN apk add --no-cache sqlite-libs ca-certificates tzdata

WORKDIR /app

ENV DOCKER=true

COPY --from=builder /app/traffiqueu-server .

RUN mkdir -p /db

EXPOSE 6270

CMD ["./traffiqueu-server"]
