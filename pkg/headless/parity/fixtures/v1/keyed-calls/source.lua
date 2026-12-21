local set = ctx.state.set
set("steps", 2)
set("steps", nil)
set("steps", "two")
set("sptes", 1)
share("alert_level", false)
share("extra", {x = true})
emit("event", {x = true})
emit(1, "message")
