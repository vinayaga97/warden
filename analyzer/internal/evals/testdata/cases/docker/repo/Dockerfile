FROM golang:1.24 AS build
WORKDIR /src
COPY . .
RUN go build -o /app .

FROM build AS test
RUN go test ./...

FROM alpine
COPY --from=build /app /app
ENTRYPOINT ["/app"]
