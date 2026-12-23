# Runtime image. The binary is built outside (make docker, or GoReleaser) with the web UI
# embedded, so this needs no Node or Go image. Context: the binary at
# <os>/<arch>/noct (as GoReleaser lays it out), LICENSE, NOTICE, licenses/ and
# deploy/docker-data (an empty directory, so /data exists owned by the nonroot user).
# The digest is the multi-arch index, so it covers every platform.
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
ARG TARGETPLATFORM
COPY $TARGETPLATFORM/noct /noct
COPY LICENSE NOTICE /licenses/
COPY licenses /licenses/
# The database lives in /data; it must be writable by the nonroot user (uid 65532).
COPY --chown=65532:65532 deploy/docker-data /data
ENV DATA_DIR=/data ADDR=:8080
VOLUME /data
EXPOSE 8080
USER 65532:65532
HEALTHCHECK --interval=30s --timeout=10s --start-period=30s --retries=3 CMD ["/noct","healthcheck"]
ENTRYPOINT ["/noct"]
