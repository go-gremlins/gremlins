FROM golang:1.27@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a

ARG TARGETPLATFORM
COPY $TARGETPLATFORM/gremlins /usr/bin/
# Written by hand: groupadd/adduser abort under CI's QEMU emulation ("Cannot open audit interface").
RUN echo 'nonroot:x:1000:' >> /etc/group \
    && echo 'nonroot:x:1000:1000::/home/nonroot:/bin/sh' >> /etc/passwd \
    && mkdir -p /home/nonroot && chown 1000:1000 /home/nonroot
USER nonroot:nonroot

CMD ["gremlins"]
