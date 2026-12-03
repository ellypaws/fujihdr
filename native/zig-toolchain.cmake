# Builds with zig's bundled clang and mingw-w64 so no Visual Studio install is needed.
# ZIG_WRAPPERS holds the ar and ranlib shims that scripts/native.ts writes.
find_program(ZIG zig REQUIRED)
set(CMAKE_SYSTEM_NAME Windows)
set(CMAKE_SYSTEM_PROCESSOR x86_64)
set(CMAKE_C_COMPILER "${ZIG}" cc)
set(CMAKE_CXX_COMPILER "${ZIG}" c++)
file(TO_CMAKE_PATH "$ENV{ZIG_WRAPPERS}" ZIG_WRAPPERS)
set(CMAKE_AR "${ZIG_WRAPPERS}/zig-ar.cmd")
set(CMAKE_RANLIB "${ZIG_WRAPPERS}/zig-ranlib.cmd")
set(CMAKE_C_FLAGS_INIT "-target x86_64-windows-gnu")
set(CMAKE_CXX_FLAGS_INIT "-target x86_64-windows-gnu")
set(CMAKE_TRY_COMPILE_TARGET_TYPE STATIC_LIBRARY)
