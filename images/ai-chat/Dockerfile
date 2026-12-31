# syntax=mirror.gcr.io/docker/dockerfile:1.7
# Answers: llama.cpp's server with one model in it. One target for each model of docs/operator/ai-models.md.
# It needs no internet and writes nothing. How to build it: images/README.md.

# b13728, for cards of NVIDIA with a driver for CUDA 12.8 or newer.
FROM ghcr.io/ggml-org/llama.cpp:server-cuda-b13728@sha256:e338e717d16dca5cfcfc65164fa480004429a414af71eff50e3acab935da4274 AS server
USER 10001
EXPOSE 8080
HEALTHCHECK NONE
# --ctx-size is shared by the places of --parallel: 16384 tokens for each, as in the door's table (AtOnce).
# --log-disable and --no-slots: the words of a customer are nowhere to be read.
ENTRYPOINT ["/app/llama-server", "--model", "/model.gguf", "--host", "0.0.0.0", "--port", "8080", \
  "--n-gpu-layers", "999", "--jinja", "--log-disable", "--no-slots", "--no-webui"]

FROM server AS gpt-oss-20b
ADD --checksum=sha256:27cd6c432c7672cb812a92f611cf3ba7bbc35928262bb1e1253ff4ee6ae35901 --chmod=444 \
  https://huggingface.co/ggml-org/gpt-oss-20b-GGUF/resolve/41e8a94d15d62070b36cf4553a0250717ecf46b8/gpt-oss-20b-MXFP4.gguf /model.gguf
CMD ["--alias", "gpt-oss-20b", "--ctx-size", "65536", "--parallel", "4"]

FROM server AS qwen3.8-27b
ADD --checksum=sha256:53c76c79094c8f908c185c12a7b341454be014f18bf43f140c4589890657c8cb --chmod=444 \
  https://huggingface.co/ggml-org/Qwen3.8-27B-GGUF/resolve/04022f64f79dd60cc01a1916a0021683f6bf5a06/Qwen3.8-27B-Q4_K_M.gguf /model.gguf
CMD ["--alias", "qwen3.8-27b", "--ctx-size", "32768", "--parallel", "2"]

FROM server AS gemma-4-12b
ADD --checksum=sha256:93567e57a8fe10b23569b9d9ec38cd005deedf71e29477c421a4b83f418a538b --chmod=444 \
  https://huggingface.co/google/gemma-4-12B-it-qat-q4_0-gguf/resolve/29d097773436b69ff9feafd636ab4cf873786537/gemma-4-12b-it-qat-q4_0.gguf /model.gguf
CMD ["--alias", "gemma-4-12b", "--ctx-size", "32768", "--parallel", "2"]
