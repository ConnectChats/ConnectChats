# The ConnectChats MVP (mvp/), built with the encryption core (go/) it seals with.
# Used by the deploy buttons in README.md (Render, Heroku, DigitalOcean) and by docker-compose.yml.
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go/go.mod go/go.sum go/
COPY mvp/go.mod mvp/go.sum mvp/
RUN cd mvp && go mod download
COPY go/ go/
COPY mvp/ mvp/
RUN cd mvp && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/connectchats .

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/connectchats /connectchats
ENV PORT=8080
EXPOSE 8080
ENTRYPOINT ["/connectchats"]
