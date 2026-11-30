FROM ubuntu@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
RUN useradd app
USER app
USER root
CMD ["worker"]
