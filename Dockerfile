FROM golang:1.27@sha256:69a66737734b5ce5a8fd0d5f4a6f2cfa052d4c5771d9617947b0603680551deb

ARG TARGETPLATFORM
COPY $TARGETPLATFORM/gremlins /usr/bin/
# Written by hand: groupadd/adduser abort under CI's QEMU emulation ("Cannot open audit interface").
RUN echo 'nonroot:x:1000:' >> /etc/group \
    && echo 'nonroot:x:1000:1000::/home/nonroot:/bin/sh' >> /etc/passwd \
    && mkdir -p /home/nonroot && chown 1000:1000 /home/nonroot
USER nonroot:nonroot

CMD ["gremlins"]
