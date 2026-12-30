# Optional PostgreSQL 17 image for explicitly non-root deployments.
# Review and scan a new upstream digest before updating this pin.
FROM postgres:17-alpine@sha256:84962f84a57fd2e6333de040999ad81cb6497e10bbf428579955fec06c5db325
USER root
# The upstream entrypoint uses gosu only when started as root. This image always
# starts as postgres, so the unused privilege-switching binary is unnecessary.
RUN apk upgrade --no-cache \
    && rm /usr/local/bin/gosu \
    && rm -f /usr/local/bin/su-exec
USER 70:70
