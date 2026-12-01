FROM golang:1.27

ARG TARGETPLATFORM
COPY $TARGETPLATFORM/gremlins /usr/bin/
# Written by hand: groupadd/adduser abort under CI's QEMU emulation ("Cannot open audit interface").
RUN echo 'nonroot:x:1000:' >> /etc/group \
    && echo 'nonroot:x:1000:1000::/home/nonroot:/bin/sh' >> /etc/passwd \
    && mkdir -p /home/nonroot && chown 1000:1000 /home/nonroot
USER nonroot:nonroot

CMD ["gremlins"]
