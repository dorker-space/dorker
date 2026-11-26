FROM postgres:16-bookworm

# Matching uses the same real semver extension as the Python database.
RUN apt-get update && apt-get install -y --no-install-recommends postgresql-16-semver && apt-get clean
