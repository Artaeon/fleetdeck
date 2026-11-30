FROM twinproduction/gatus:v5.38.0@sha256:085ed63da963728965d00a3c78aa6167e3bf135218485b893201758e079e8415 AS upstream
FROM alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf
COPY --from=upstream /gatus /gatus
COPY --from=upstream /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
RUN mkdir -p /data /config && chown 65532:65532 /data
ENV GATUS_CONFIG_PATH=/config/config.yaml
USER 65532:65532
ENTRYPOINT ["/gatus"]
