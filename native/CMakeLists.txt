cmake_minimum_required(VERSION 3.24)
project(image_worker LANGUAGES C CXX)

set(CMAKE_CXX_STANDARD 17)
set(CMAKE_CXX_STANDARD_REQUIRED ON)

# On some macOS runners CMake leaves the compiler ID empty and omits both flags.
if(APPLE AND NOT CMAKE_CXX_COMPILER_ID)
  add_compile_options(-std=c++17 "$<$<CONFIG:Release>:-O3>")
  add_compile_definitions("$<$<CONFIG:Release>:NDEBUG>")
endif()

set(DEPS "" CACHE PATH "Directory holding the LibRaw and libultrahdr checkouts")
set(PREFIX "" CACHE PATH "Prefix holding the libjpeg-turbo install")
set(BUILT "" CACHE PATH "Directory holding the libheif and kvazaar builds")

# LibRaw and libultrahdr are compiled from source here because their own build
# files pass flags zig's clang rejects.
file(GLOB_RECURSE LIBRAW_SRC "${DEPS}/LibRaw/src/*.cpp")
list(FILTER LIBRAW_SRC EXCLUDE REGEX "_ph\\.cpp$")
add_library(raw STATIC ${LIBRAW_SRC})
target_include_directories(raw PUBLIC "${DEPS}/LibRaw")
target_compile_definitions(raw PUBLIC LIBRAW_NODLL LIBRAW_NOTHREADS)
target_compile_options(raw PRIVATE -w)

file(GLOB UHDR_SRC "${DEPS}/libultrahdr/lib/src/*.cpp")
if(CMAKE_SYSTEM_PROCESSOR MATCHES "^(arm64|aarch64)$")
  file(GLOB NEON_SRC "${DEPS}/libultrahdr/lib/src/dsp/arm/*.cpp")
  list(APPEND UHDR_SRC ${NEON_SRC})
endif()
file(GLOB_RECURSE IMAGE_IO_SRC "${DEPS}/libultrahdr/third_party/image_io/src/*.cc")
add_library(uhdr STATIC ${UHDR_SRC} ${IMAGE_IO_SRC})
target_include_directories(uhdr
  PUBLIC "${DEPS}/libultrahdr"
  PRIVATE
    "${DEPS}/libultrahdr/lib/include"
    "${DEPS}/libultrahdr/third_party/image_io/includes"
    "${DEPS}/libultrahdr/third_party/image_io/src/modp_b64"
    "${DEPS}/libultrahdr/third_party/image_io/src/modp_b64/modp_b64"
    "${PREFIX}/include")
# Both metadata forms are written: ISO 21496-1 for Apple and current Chrome, XMP for older readers.
target_compile_definitions(uhdr PRIVATE UHDR_ENABLE_INTRINSICS UHDR_WRITE_XMP UHDR_WRITE_ISO)
target_compile_options(uhdr PRIVATE -w)
target_link_libraries(uhdr PUBLIC "${PREFIX}/lib/libjpeg.a")

add_executable(image-worker image-worker/main.cpp)
target_include_directories(image-worker PRIVATE
  "${DEPS}/libultrahdr/lib/include"
  "${DEPS}/libultrahdr/third_party/image_io/includes"
  "${DEPS}/libheif/libheif/api"
  "${BUILT}/libheif"
  "${PREFIX}/include")
target_compile_definitions(image-worker PRIVATE LIBHEIF_STATIC_BUILD WITH_EXPERIMENTAL_GAIN_MAP=1)
target_link_libraries(image-worker PRIVATE
  raw uhdr "${BUILT}/libheif/libheif/libheif.a" "${BUILT}/kvazaar/libkvazaar.a")
if(WIN32)
  target_link_libraries(image-worker PRIVATE ws2_32)
  target_link_options(image-worker PRIVATE -static)
else()
  find_package(Threads REQUIRED)
  target_link_libraries(image-worker PRIVATE Threads::Threads)
endif()
