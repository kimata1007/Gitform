FROM golang:1.27.5 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /gitform ./cmd/gitform

FROM debian:stable-slim
ARG TARGETARCH
RUN apt-get update && apt-get install -y --no-install-recommends git ca-certificates curl && rm -rf /var/lib/apt/lists/* && useradd -m -u 10001 gitform
# GitHub CLI v2.108.0; SHA256 from official release asset metadata.
RUN set -eu; \
    case "$TARGETARCH" in \
      amd64) checksum=09e70fd99387e52be0194131aafbac111d3404970ccc0a936f77654bba5f691e ;; \
      arm64) checksum=46bb1b078dc84ce817b6a14dc1eeb3e1d7c7e6c16f61a84b73ed8a2f4466df02 ;; \
      *) exit 1 ;; \
    esac; \
    curl -fsSL "https://github.com/cli/cli/releases/download/v2.108.0/gh_2.108.0_linux_${TARGETARCH}.tar.gz" -o /tmp/gh.tar.gz; \
    echo "$checksum  /tmp/gh.tar.gz" | sha256sum -c -; \
    tar -xzf /tmp/gh.tar.gz -C /tmp; \
    install -m 0755 "/tmp/gh_2.108.0_linux_${TARGETARCH}/bin/gh" /usr/local/bin/gh; \
    rm -rf /tmp/gh.tar.gz "/tmp/gh_2.108.0_linux_${TARGETARCH}"
COPY --from=build /gitform /usr/local/bin/gitform
USER 10001
ENV GITFORM_HOST=0.0.0.0 GITFORM_PORT=8443 GITFORM_DB_PATH=/home/gitform/data/state.db
EXPOSE 8443
ENTRYPOINT ["gitform", "agent", "serve"]
