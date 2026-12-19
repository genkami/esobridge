# The demo site: site.bf, a web server written in Brainfuck, running on
# esobridge. See examples/site/README.md.
#
#   docker build -t esobridge-site .
#   docker run --rm -p 8080:8080 esobridge-site

FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY protocol ./protocol
COPY host ./host
COPY guest ./guest
COPY brainfuck ./brainfuck
COPY whitespace ./whitespace
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ ./cmd/esobridge ./cmd/brainfuck

FROM alpine:3.22
RUN adduser -D -H -u 10001 esobridge \
    && mkdir /data \
    && chown esobridge /data
COPY --from=build /out/esobridge /out/brainfuck /usr/local/bin/
COPY examples/site/site.bf /site/site.bf
COPY examples/site/www /site/www
COPY examples/site/template /site/template
USER esobridge

# PORT is the port to listen on. Render sets it for a web service.
ENV PORT=8080
EXPOSE 8080

# The guest may read the pages and the template, write the TODO databases
# of the visitors in /data, and listen on the one address. /data is lost
# with the container unless a volume is mounted there.
CMD ["sh", "-c", "exec esobridge run --dir /site/www:/www:ro --dir /site/template:/template:ro --dir /data:/data --allow-listen 0.0.0.0:$PORT --arg 0.0.0.0:$PORT -- brainfuck run /site/site.bf"]
