FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod ./
COPY *.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/data-example .

FROM busybox:1.37
COPY --from=build /out/data-example /data-example
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
USER 65534
EXPOSE 8080
ENTRYPOINT ["/data-example"]
