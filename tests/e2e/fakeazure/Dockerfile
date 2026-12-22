FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY tests/e2e/fakeazure ./tests/e2e/fakeazure
RUN CGO_ENABLED=0 go build -o /out/fakeazure ./tests/e2e/fakeazure

FROM alpine:3.22
COPY --from=build /out/fakeazure /fakeazure
USER nobody
EXPOSE 8090
ENTRYPOINT ["/fakeazure"]
