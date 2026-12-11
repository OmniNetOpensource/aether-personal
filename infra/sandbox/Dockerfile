# 本镜像固定沙箱与浏览器运行依赖；进程等 AgenticFS 挂载后按需分别启动，模板快照不携带用户配置或令牌。
FROM fc-e2b-registry.ap-southeast-1.cr.aliyuncs.com/runtime/desktop:v0.0.44
USER root
COPY --chmod=755 infra/sandbox/build.sh /opt/aether/
RUN /opt/aether/build.sh
COPY --chmod=755 infra/sandbox/start.sh /opt/aether/start.sh
COPY --chmod=644 infra/sandbox/agent-browser.json /opt/aether/agent-browser.json
COPY --chmod=755 infra/sandbox/skills/ /opt/aether/skills/
RUN python3 -m json.tool /opt/aether/agent-browser.json >/dev/null \
    && python3 /opt/aether/skills/slides/thumbnail.py --help >/dev/null \
    && python3 /opt/aether/skills/video/video_tool.py --help >/dev/null \
    && python3 /opt/aether/skills/video/video_edit.py --help >/dev/null \
    && node -c /opt/aether/skills/slides/render_slides.cjs
ENV WORKSPACE=/mnt/workspace AIO_SANDBOX_HOME=/mnt/workspace AIO_DEFAULT_USER=user \
    AGENT_BROWSER_CONFIG=/opt/aether/agent-browser.json \
    AGENT_BROWSER_SKILLS_DIR=/opt/aether/agent-browser-skills
WORKDIR /mnt/workspace
