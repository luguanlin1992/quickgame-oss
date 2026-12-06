if(NOT TARGET quickgame_frame_kcp)
    add_library(quickgame_frame_kcp STATIC
        "${CMAKE_CURRENT_LIST_DIR}/FrameKcpBinding.cpp"
        "${CMAKE_CURRENT_LIST_DIR}/FrameKcpSocket.cpp"
        "${CMAKE_CURRENT_LIST_DIR}/third_party/kcp/ikcp.c"
    )
    target_compile_features(quickgame_frame_kcp PRIVATE cxx_std_17)
    target_link_libraries(quickgame_frame_kcp PRIVATE ${ENGINE_NAME})
endif()
