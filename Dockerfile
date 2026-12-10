FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/teamx ./cmd/teamx

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/teamx /usr/local/bin/teamx
EXPOSE 8765
ENV TEAMX_ADDR=0.0.0.0:8765
ENTRYPOINT ["/usr/local/bin/teamx"]
CMD ["serve"]
