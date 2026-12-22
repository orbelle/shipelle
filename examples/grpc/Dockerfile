FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod ./
COPY *.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/grpc-example .

FROM busybox:1.37
COPY --from=build /out/grpc-example /grpc-example
USER 65534
EXPOSE 8080 9090
ENTRYPOINT ["/grpc-example"]
