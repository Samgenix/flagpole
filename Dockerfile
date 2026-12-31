# One Dockerfile for the three Go programs. Build each with its name:
#   docker build --build-arg CMD=server -t flagpole-server:dev .
# CMD is server, agent or demo (a folder under cmd/).
FROM golang:1.27 AS build
WORKDIR /src
# Dependencies first, so this layer is reused until go.mod changes.
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG CMD
# CGO_ENABLED=0 gives a binary with no C library to load, so the final image needs none.
RUN CGO_ENABLED=0 go build -o /app ./cmd/${CMD}

# No shell and no package manager: only the binary. Runs as user 65532, not root.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /app /app
ENTRYPOINT ["/app"]
