# Runtime image for the experimental microservice and the load generator.
# The binaries are static (CGO disabled) and cross-compiled on the host by
# scripts/build-images.ps1, so the image needs no base image and the build
# needs no registry access. (No shell inside: use
# "kubectl exec <pod> -- /usr/local/bin/service -admin-sleep-ms 100".)
FROM scratch

COPY --chmod=0755 bin/service bin/loadgen /usr/local/bin/

USER 65532:65532
EXPOSE 5000
ENTRYPOINT ["/usr/local/bin/service"]
