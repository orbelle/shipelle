FROM golang:1.26 AS build
ARG VERSION=dev
ARG COMMIT=none
ARG ARCHIVE_FROM=
ARG ARCHIVE_KEEP=5
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY scripts ./scripts
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X github.com/orbelle/shipelle/internal/cli.Version=${VERSION}" -o /out/root/shipelle ./cmd/shipelle
RUN BUILD_TIME="$(date -u +%Y-%m-%d-%H-%M-%S)" && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X github.com/orbelle/shipelle/internal/buildinfo.Version=${VERSION} -X github.com/orbelle/shipelle/internal/buildinfo.BuildTime=${BUILD_TIME} -X github.com/orbelle/shipelle/internal/buildinfo.Commit=${COMMIT}" -o /out/root/shipelle-server ./cmd/shipelle-server
RUN scripts/build-shipelle.sh "${VERSION}" /dist && cp scripts/install.sh /dist/install.sh
RUN CGO_ENABLED=0 go build -trimpath -o /out/shipelle-dist-archive ./cmd/shipelle-dist-archive
RUN if [ -n "${ARCHIVE_FROM}" ]; then /out/shipelle-dist-archive --from "${ARCHIVE_FROM}" --own "${VERSION}" --keep "${ARCHIVE_KEEP}" --out /dist; fi

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/root/ /
COPY --from=build /dist /dist
ENTRYPOINT ["/shipelle"]
