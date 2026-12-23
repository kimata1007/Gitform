FROM golang:1.27.5 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /gitform ./cmd/gitform

FROM debian:stable-slim
RUN apt-get update && apt-get install -y --no-install-recommends git ca-certificates && rm -rf /var/lib/apt/lists/* && useradd -m -u 10001 gitform
COPY --from=build /gitform /usr/local/bin/gitform
USER 10001
ENV GITFORM_CONTROLLER_HOST=0.0.0.0 GITFORM_CONTROLLER_PORT=8443 GITFORM_CONTROLLER_DB_PATH=/home/gitform/data/state.db
EXPOSE 8443
ENTRYPOINT ["gitform", "controller", "serve"]
