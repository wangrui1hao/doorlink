FROM golang:1.27.4-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY *.go ./
COPY web/ ./web/
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 GOAMD64=v1 go build -trimpath -ldflags="-s -w" -o /doorlink .

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /doorlink /doorlink
COPY LICENSE /licenses/DoorLink-LICENSE
COPY third_party/ /licenses/third_party/
USER 65532:65532
ENTRYPOINT ["/doorlink"]
CMD ["-config", "/config/station.json"]
