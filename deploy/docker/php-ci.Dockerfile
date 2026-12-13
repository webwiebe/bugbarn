# PHP SDK tests with line coverage, run inside BuildKit so they need no docker
# daemon (the ssd2 agents have a buildkit sidecar and no `docker run`).
#
#   docker buildx build -f deploy/docker/php-ci.Dockerfile --target report \
#     --output type=local,dest=<dir> .
#
# The `test` stage fails the build when composer, phpunit or the pcov install
# fails. The `report` stage holds only the phpunit text report, which
# scripts/check-sdk-coverage.sh reads for its "Lines:" total.
FROM composer:2.8 AS test
COPY sdks/php/ /src/
RUN mkdir -p /out && (sh /src/scripts/ci-test.sh >/out/report.txt 2>&1 || { cat /out/report.txt; exit 1; })

FROM scratch AS report
COPY --from=test /out/report.txt /report.txt
