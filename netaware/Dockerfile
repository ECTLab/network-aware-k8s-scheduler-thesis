# Runtime image for the NetworkAware scheduler and the redeployment
# controller. The binaries are static (CGO disabled) and cross-compiled on
# the host by scripts/build-images.ps1, so the image needs no base image and
# the build needs no registry access.
FROM scratch

COPY --chmod=0755 bin/netaware-scheduler bin/netaware-rescheduler /usr/local/bin/

USER 65532:65532
