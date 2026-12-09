# e2e-block: a minimal static block CSI driver for the e2e job (see
# main.go). Statically linked, so the image is the binary alone.
FROM scratch
COPY csi-block /csi-block
ENTRYPOINT ["/csi-block"]
