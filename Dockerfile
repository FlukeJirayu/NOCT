# Runtime image. The binary is built outside (make docker, or GoReleaser) with the web UI
# embedded, so this needs no Node or Go image. Context: the binary at
# <os>/<arch>/noct (as GoReleaser lays it out), LICENSE, NOTICE, licenses/ and
# deploy/docker-data (an empty directory, so /data exists owned by the nonroot user).
FROM gcr.io/distroless/static-debian12:nonroot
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
ENTRYPOINT ["/noct"]
