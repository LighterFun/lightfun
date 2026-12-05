FROM node:20-bookworm-slim AS web
RUN corepack enable && corepack prepare pnpm@9.12.3 --activate
WORKDIR /app

COPY package.json pnpm-workspace.yaml tsconfig.base.json ./
COPY packages/shared/package.json ./packages/shared/
COPY packages/contracts/package.json ./packages/contracts/
COPY apps/web/package.json ./apps/web/

RUN pnpm install --no-frozen-lockfile

COPY packages ./packages
COPY apps/web ./apps/web

RUN pnpm --filter @lighter-pad/shared build && pnpm --filter @lighter-pad/web build

FROM golang:1.24-alpine AS api
ENV GOTOOLCHAIN=auto
WORKDIR /src
COPY apps/api/go.mod apps/api/go.sum ./
RUN go mod download
COPY apps/api/*.go ./
COPY apps/api/fonts ./fonts
COPY apps/api/assets ./assets
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/lightfun-api .

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app

COPY --from=api /out/lightfun-api /app/lightfun-api
COPY --from=web /app/apps/web/dist /app/web/dist

ENV PORT=4010
ENV HOST=0.0.0.0
ENV DATABASE_URL=file:/app/data/lighterpad.db
ENV SERVE_STATIC=true
ENV WEB_DIST_DIR=/app/web/dist

RUN mkdir -p /app/data

EXPOSE 4010
CMD ["/app/lightfun-api"]
