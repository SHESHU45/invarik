# The published arm64 image of alfio 2.0-M4-2407 ships an x86 (musl) JDK and crashes on Apple Silicon.
# Re-host the same application files on a native arm64 JRE. App code is unchanged.
FROM eclipse-temurin:17-jre
COPY --from=alfio/alf.io:2.0-M4-2407 /home/alfio/app /home/alfio/app
WORKDIR /home/alfio/app
ENV LANG=en_US.UTF-8 ALFIO_LOG_STDOUT_ONLY=true ALFIO_JAVA_OPTS="" \
    ALFIO_PERFORMANCE_OPTS="-Dspring.jmx.enabled=false -Dlog4j2.disableJmx=true"
CMD java $ALFIO_JAVA_OPTS $ALFIO_PERFORMANCE_OPTS -XX:+UseContainerSupport -cp "./WEB-INF/classes:./resources:./WEB-INF/lib/*:./WEB-INF/lib-provided/*" alfio.config.SpringBootLauncher
