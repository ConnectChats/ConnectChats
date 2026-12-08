# ConnectChats self-hosted (selfhost/), built with the encryption core (go/) it seals with.
# Used by the deploy buttons in README.md (Render, Heroku, DigitalOcean) and by docker-compose.yml.
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go/go.mod go/go.sum go/
COPY selfhost/go.mod selfhost/go.sum selfhost/
RUN cd selfhost && go mod download
COPY go/ go/
COPY selfhost/ selfhost/
RUN cd selfhost && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/connectchats .

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/connectchats /connectchats
ENV PORT=8080
EXPOSE 8080
ENTRYPOINT ["/connectchats"]
