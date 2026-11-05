# Collector image. collector.py uses only the Python standard library, so
# the build needs neither PyPI nor Docker Hub access beyond the local
# python:3.12-slim base image.
FROM python:3.12-slim

WORKDIR /app
COPY collector.py .
RUN mkdir -p /data

EXPOSE 8000
CMD ["python", "-u", "collector.py"]
