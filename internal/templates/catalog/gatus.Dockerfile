FROM busybox:1.37.0@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec AS tools
RUN mkdir -p /data && touch /data/.keep
FROM twinproduction/gatus:v5.38.0@sha256:085ed63da963728965d00a3c78aa6167e3bf135218485b893201758e079e8415
COPY --from=tools /bin/busybox /bin/busybox
COPY --from=tools --chown=65532:65532 /data /data
USER 65532:65532
