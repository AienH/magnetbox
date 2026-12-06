# Frontend image for Method B: nginx + the built React UI in ONE image.
# Stage 1 (node) compiles the UI; stage 2 (nginx) packages it.
# The nginx config is templated: MAGNETBOX_API is rendered in
# at container start (docker-entrypoint.d/40-render-backend.sh), so the same
# image can front ANY backend - the one in this compose file, or one elsewhere.
FROM node:22-alpine AS build
WORKDIR /app
# Source first, THEN npm ci: any stale node_modules in the context is
# overwritten by the fresh install (keeps tsc/vite executable bits intact).
COPY web/ ./web/
RUN npm ci --prefix web
RUN npm run build --prefix web

FROM nginx:alpine
COPY --from=build /app/internal/webui/dist/ /usr/share/nginx/html/
COPY nginx.conf.template /etc/nginx/nginx.conf.template
COPY docker-entrypoint.d/40-render-backend.sh /docker-entrypoint.d/40-render-backend.sh
# uploaded files may carry Windows CRLF line endings: strip them (a \r in the
# shebang makes the entrypoint fail with "not found") and make the script executable
RUN sed -i 's/\r$//' /etc/nginx/nginx.conf.template /docker-entrypoint.d/40-render-backend.sh \
    && chmod +x /docker-entrypoint.d/40-render-backend.sh
