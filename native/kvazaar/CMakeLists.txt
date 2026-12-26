cmake_minimum_required(VERSION 3.24)
project(kvazaar C)

set(SRC "" CACHE PATH "The kvazaar checkout")

# Compiled from source here because kvazaar's own build file passes flags zig's clang rejects.
file(GLOB LIB "${SRC}/src/*.c")
list(FILTER LIB EXCLUDE REGEX "/(encmain|cli|yuv_io)\.c$")
file(GLOB_RECURSE STRATEGIES "${SRC}/src/strategies/*.c")
file(GLOB AVX2 "${SRC}/src/strategies/avx2/*.c")
file(GLOB SSE41 "${SRC}/src/strategies/sse41/*.c")

add_library(kvazaar STATIC ${LIB} ${STRATEGIES} "${SRC}/src/extras/libmd5.c")
target_include_directories(kvazaar PRIVATE "${SRC}/src" "${SRC}/src/extras" "${SRC}/src/strategies")
target_compile_definitions(kvazaar PRIVATE KVZ_STATIC_LIB KVZ_VERSION=2.3.2)
target_compile_options(kvazaar PRIVATE -w)
if(CMAKE_SYSTEM_PROCESSOR MATCHES "^(x86_64|AMD64|amd64)$")
  set_property(SOURCE ${AVX2} APPEND PROPERTY COMPILE_FLAGS "-mavx2 -mbmi -mpopcnt -mlzcnt -mbmi2")
  set_property(SOURCE ${SSE41} APPEND PROPERTY COMPILE_FLAGS "-msse4.1")
endif()
