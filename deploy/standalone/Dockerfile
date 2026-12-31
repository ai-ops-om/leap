FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata
ARG TARGETARCH
COPY bin/leap-linux-${TARGETARCH} /usr/local/bin/leap
EXPOSE 8080 80 443
VOLUME /data
ENTRYPOINT ["/usr/local/bin/leap"]
CMD ["--data-dir", "/data"]
