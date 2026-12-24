module EditorTest exposing (suite)

import Api
import Dict
import Expect
import Fixture
import Form
import Json.Encode as E
import Page.Editor as Editor exposing (Action(..), Msg(..), Request(..))
import Photos
import Test exposing (Test, describe, test)
import Text


step : Msg -> Editor.Model -> Editor.Model
step msg model =
    Editor.update msg model |> (\( m, _, _ ) -> m)


loaded : Editor.Model
loaded =
    Editor.init (Just 4) |> Tuple.first |> step (Loaded (Ok (Fixture.event { id = 4, version = 1, summary = "Hennes" })))


{-| What the browser keeps of the form.
-}
copyOf : Editor.Model -> Maybe String
copyOf model =
    Editor.sent { model | sending = model.form } |> Api.encodeEventInput |> E.encode 0 |> Just


{-| The event opened again after its tab closed on model, and the copy
brought back with the photos the server still has of those missing.
-}
broughtBack : Api.Event -> List Api.Photo -> Editor.Model -> Editor.Model
broughtBack e photos model =
    Editor.init (Just 4)
        |> Tuple.first
        |> step (Loaded (Ok e))
        |> step (GotCopy (copyOf model))
        |> step (BroughtBack (Ok photos))


withMain : Int -> Int -> Editor.Model
withMain width height =
    let
        spec =
            Fixture.spec 2
    in
    Editor.init (Just 4)
        |> Tuple.first
        |> step (Loaded (Ok (Fixture.eventWith (Just { spec | width = width, height = height }) { id = 4, version = 1, summary = "" })))


published : Api.Event -> Api.Event
published e =
    { e | status = "published" }


frozen : Api.Event -> Api.Event
frozen e =
    { e | status = "published", slugFrozen = True }


mainEvent : Api.Event
mainEvent =
    Fixture.eventWith (Just (Fixture.spec 2)) { id = 4, version = 1, summary = "" }


changedPhoto : Api.Photo
changedPhoto =
    let
        p =
            Fixture.photo 2
    in
    { p | alt = "Deres tekst", version = 3 }


theirs : Api.Event
theirs =
    Fixture.event { id = 4, version = 2, summary = "Deres" }


gone : Api.Error
gone =
    Api.Problems [ { code = "not_found", field = Nothing, photoId = Nothing } ]


{-| Her summary typed, then a save that found the event deleted.
-}
deletedWith : String -> Editor.Model
deletedWith summary =
    loaded |> step (Set Editor.Summary summary) |> step (Run SaveDraft) |> step (Saved SaveDraft (Err gone))


{-| The photo as an upload into slot answers with it.
-}
added : Photos.Slot -> Api.Photo -> Editor.Model -> Editor.Model
added slot p model =
    Editor.applyPhotosOut (Photos.Added slot p) ( model, Cmd.none, Nothing ) |> (\( m, _, _ ) -> m)


suite : Test
suite =
    describe "Editor"
        [ describe "two editors"
            [ test "keeping hers saves it over theirs before publishing" <|
                \_ ->
                    loaded
                        |> step (Run Publish)
                        |> step (Done Publish (Err (Api.Conflict (Just theirs) [])))
                        |> step KeepMine
                        |> Editor.nextRequest Publish
                        |> Expect.equal (Update 4)
            , test "keeping hers sends it with their version as precondition" <|
                \_ ->
                    loaded
                        |> step (Run Publish)
                        |> step (Done Publish (Err (Api.Conflict (Just theirs) [])))
                        |> step KeepMine
                        |> (\m -> ( m.event |> Maybe.map .version, m.form.summary, m.busy ))
                        |> Expect.equal ( Just 2, "Hennes", Just Publish )
            , test "closing the question keeps her text, unsaved" <|
                \_ ->
                    loaded
                        |> step (Set Editor.Summary "Ny tekst")
                        |> step (Run SaveDraft)
                        |> step (Saved SaveDraft (Err (Api.Conflict (Just theirs) [])))
                        |> step CloseConflict
                        |> (\m -> ( m.conflict == Nothing, m.form.summary, Editor.isDirty m ))
                        |> Expect.equal ( True, "Ny tekst", True )
            , test "keeping her draft when theirs was published saves nothing and says so" <|
                \_ ->
                    loaded
                        |> step (Set Editor.Summary "Halvferdig")
                        |> step (Run SaveDraft)
                        |> step (Saved SaveDraft (Err (Api.Conflict (Just (published theirs)) [])))
                        |> step KeepMine
                        |> (\m -> ( m.busy, ( m.statusChanged, m.event |> Maybe.map (\e -> ( e.status, e.version )) ), ( m.form.summary, Editor.isDirty m ) ))
                        |> Expect.equal ( Nothing, ( True, Just ( "published", 2 ) ), ( "Halvferdig", True ) )
            , test "keeping her live text when theirs was hidden saves nothing" <|
                \_ ->
                    loaded
                        |> step (Done Publish (Ok (published (Fixture.event { id = 4, version = 2, summary = "Hennes" }))))
                        |> step (Set Editor.Summary "Ny")
                        |> step (Run SaveLive)
                        |> step (Saved SaveLive (Err (Api.Conflict (Just (Fixture.event { id = 4, version = 3, summary = "Deres" })) [])))
                        |> step KeepMine
                        |> (\m -> ( m.busy, m.statusChanged ))
                        |> Expect.equal ( Nothing, True )
            , test "keeping hers leaves a photo she did not touch as they changed it" <|
                \_ ->
                    withMain 1300 900
                        |> step (Set Editor.Summary "Hennes")
                        |> step (Run SaveDraft)
                        |> step (Saved SaveDraft (Err (Api.Conflict (Just { mainEvent | version = 2, mainPhoto = Just changedPhoto }) [])))
                        |> step KeepMine
                        |> (\m -> ( m.form.mainPhoto |> Maybe.map (\r -> ( r.alt, r.version )), m.busy ))
                        |> Expect.equal ( Just ( "Deres tekst", 3 ), Just SaveDraft )
            , test "keeping hers after an event conflict leaves her photo words at the version they were made from" <|
                -- The question named only the event; her photo save must
                -- still meet their change to it.
                \_ ->
                    withMain 1300 900
                        |> step (SetAlt 2 "Min tekst")
                        |> step (Run SaveDraft)
                        |> step (Saved SaveDraft (Err (Api.Conflict (Just { mainEvent | version = 2, mainPhoto = Just changedPhoto }) [])))
                        |> step KeepMine
                        |> (\m -> m.form.mainPhoto |> Maybe.map (\r -> ( r.alt, r.version )))
                        |> Expect.equal (Just ( "Min tekst", 1 ))
            , test "keeping hers twice still leaves her photo words at the version they were made from" <|
                \_ ->
                    withMain 1300 900
                        |> step (SetAlt 2 "Min tekst")
                        |> step (Run SaveDraft)
                        |> step (Saved SaveDraft (Err (Api.Conflict (Just { mainEvent | version = 2, mainPhoto = Just changedPhoto }) [])))
                        |> step KeepMine
                        |> step (Saved SaveDraft (Err (Api.Conflict (Just { mainEvent | version = 3, mainPhoto = Just changedPhoto }) [])))
                        |> step KeepMine
                        |> (\m -> m.form.mainPhoto |> Maybe.map (\r -> ( r.alt, r.version )))
                        |> Expect.equal (Just ( "Min tekst", 1 ))
            , test "keeping hers sends a photo she added since the save, and did not describe, by id" <|
                -- Theirs has the same photo with their words: hers were never
                -- changed, so they are not put to her again.
                \_ ->
                    loaded
                        |> added Photos.Main (Fixture.photo 2)
                        |> step (Run SaveDraft)
                        |> step (Saved SaveDraft (Err (Api.Conflict (Just { mainEvent | version = 2, mainPhoto = Just changedPhoto }) [])))
                        |> step KeepMine
                        |> Editor.sent
                        |> .mainPhoto
                        |> Expect.equal (Just (Api.ById 2))
            , test "keeping hers, then hiding, leaves her photo words at the version they were made from" <|
                \_ ->
                    withMain 1300 900
                        |> step (Done Publish (Ok (published { mainEvent | version = 2 })))
                        |> step (SetAlt 2 "Min tekst")
                        |> step (Run Unpublish)
                        |> step (Done Unpublish (Err (Api.Conflict (Just (published { mainEvent | version = 3, mainPhoto = Just changedPhoto })) [])))
                        |> step KeepMine
                        |> step (Done Unpublish (Ok { mainEvent | version = 4, mainPhoto = Just changedPhoto }))
                        |> (\m -> ( m.busy, m.form.mainPhoto |> Maybe.map (\r -> ( r.alt, r.version )) ))
                        |> Expect.equal ( Just SaveDraft, Just ( "Min tekst", 1 ) )
            , test "keeping hers when theirs was published takes the address it has now" <|
                -- The address field is gone once published; one she typed
                -- before would fail every save.
                \_ ->
                    loaded
                        |> step (Set Editor.Slug "min-adresse")
                        |> step (Set Editor.Summary "Halvferdig")
                        |> step (Run SaveDraft)
                        |> step (Saved SaveDraft (Err (Api.Conflict (Just (frozen theirs)) [])))
                        |> step KeepMine
                        |> (\m -> ( m.form.slug, m.form.summary ))
                        |> Expect.equal ( "kurs", "Halvferdig" )
            , test "taking theirs loads it" <|
                \_ ->
                    loaded
                        |> step (Run Publish)
                        |> step (Done Publish (Err (Api.Conflict (Just theirs) [])))
                        |> step TakeTheirs
                        |> (\m -> ( m.form.summary, Editor.isDirty m ))
                        |> Expect.equal ( "Deres", False )
            ]
        , describe "a photo changed elsewhere"
            [ test "goes by id when she did not describe it, so it is never put to her" <|
                \_ ->
                    withMain 1300 900
                        |> step (Set Editor.Summary "Ny")
                        |> step (Run SaveDraft)
                        |> Editor.sent
                        |> .mainPhoto
                        |> Expect.equal (Just (Api.ById 2))
            , test "goes with her words, at the version they were made from, when she described it" <|
                \_ ->
                    withMain 1300 900
                        |> step (SetAlt 2 "Min tekst")
                        |> step (Run SaveDraft)
                        |> Editor.sent
                        |> .mainPhoto
                        |> Expect.equal (Just (Api.WithWords { id = 2, alt = "Min tekst", caption = "", photographerId = Nothing, version = 1 }))
            , test "goes by id when she added it, though a crop answer since carried their words" <|
                -- The answer refreshes what the page knows of the photo, not
                -- what her words were made from.
                \_ ->
                    Editor.init Nothing
                        |> Tuple.first
                        |> added Photos.Main (Fixture.photo 2)
                        |> step (CropSaved (Ok changedPhoto))
                        |> step (Run SaveDraft)
                        |> Editor.sent
                        |> .mainPhoto
                        |> Expect.equal (Just (Api.ById 2))
            , test "chosen again as the same file keeps her words, at the version they were made from" <|
                \_ ->
                    withMain 1300 900
                        |> step (SetCaption 2 "Min bildetekst")
                        |> added Photos.Main { changedPhoto | caption = "Deres bildetekst" }
                        |> step (Run SaveDraft)
                        |> Editor.sent
                        |> .mainPhoto
                        |> Expect.equal (Just (Api.WithWords { id = 2, alt = "Bilde 2", caption = "Min bildetekst", photographerId = Nothing, version = 1 }))
            , test "using theirs takes their words for that photo and saves the rest" <|
                \_ ->
                    withMain 1300 900
                        |> step (SetAlt 2 "Min tekst")
                        |> step (Run SaveDraft)
                        |> step (Saved SaveDraft (Err (Api.Conflict (Just mainEvent) [ changedPhoto ])))
                        |> step TakeTheirs
                        |> (\m -> ( m.form.mainPhoto |> Maybe.map (\r -> ( r.alt, r.version )), m.busy ))
                        |> Expect.equal ( Just ( "Deres tekst", 3 ), Just SaveDraft )
            , test "using hers keeps her words at their version" <|
                \_ ->
                    withMain 1300 900
                        |> step (SetAlt 2 "Min tekst")
                        |> step (Run SaveDraft)
                        |> step (Saved SaveDraft (Err (Api.Conflict (Just mainEvent) [ changedPhoto ])))
                        |> step KeepMine
                        |> (\m -> ( m.form.mainPhoto |> Maybe.map (\r -> ( r.alt, r.version )), Editor.nextRequest SaveDraft m ))
                        |> Expect.equal ( Just ( "Min tekst", 3 ), Update 4 )
            , test "using theirs when the event changed too asks about the event before saving" <|
                \_ ->
                    withMain 1300 900
                        |> step (SetAlt 2 "Min tekst")
                        |> step (Run SaveDraft)
                        |> step (Saved SaveDraft (Err (Api.Conflict (Just (published { mainEvent | version = 2 })) [ changedPhoto ])))
                        |> step TakeTheirs
                        |> (\m -> ( m.busy, m.conflict |> Maybe.map (\c -> List.length c.photos), m.form.mainPhoto |> Maybe.map (\r -> ( r.alt, r.version )) ))
                        |> Expect.equal ( Nothing, Just 0, Just ( "Deres tekst", 3 ) )
            , test "using hers when the event changed too asks about the event, then keeps her photo choice" <|
                \_ ->
                    withMain 1300 900
                        |> step (SetAlt 2 "Min tekst")
                        |> step (Run SaveDraft)
                        |> step (Saved SaveDraft (Err (Api.Conflict (Just { mainEvent | version = 2, mainPhoto = Just changedPhoto }) [ changedPhoto ])))
                        |> step KeepMine
                        |> (\m -> ( m.busy, m.conflict |> Maybe.map (\c -> List.length c.photos) ))
                        |> Expect.equal ( Nothing, Just 0 )
            , test "and her event choice then saves her photo words at their version" <|
                \_ ->
                    withMain 1300 900
                        |> step (SetAlt 2 "Min tekst")
                        |> step (Run SaveDraft)
                        |> step (Saved SaveDraft (Err (Api.Conflict (Just { mainEvent | version = 2, mainPhoto = Just changedPhoto }) [ changedPhoto ])))
                        |> step KeepMine
                        |> step KeepMine
                        |> (\m -> ( m.busy, m.form.mainPhoto |> Maybe.map (\r -> ( r.alt, r.version )) ))
                        |> Expect.equal ( Just SaveDraft, Just ( "Min tekst", 3 ) )
            ]
        , test "the preview is drawn again once its photo is ready" <|
            \_ ->
                let
                    spec =
                        Fixture.spec 2

                    before =
                        Editor.init (Just 4)
                            |> Tuple.first
                            |> step (Loaded (Ok (Fixture.eventWith (Just { spec | state = "preparing" }) { id = 4, version = 1, summary = "" })))

                    after =
                        step (PhotosMsg (Photos.GotStatuses [ 2 ] (Ok (Dict.singleton 2 { state = Api.Ready, done = 9, total = 9, previewReady = True })))) before
                in
                Expect.greaterThan before.preview.seq after.preview.seq
        , test "a status asked before a crop was saved does not end the new build" <|
            \_ ->
                let
                    spec =
                        Fixture.spec 2

                    preparing =
                        Fixture.photoWith { spec | state = "preparing" }
                in
                Editor.init (Just 4)
                    |> Tuple.first
                    |> step (Loaded (Ok (Fixture.eventWith (Just { spec | state = "preparing" }) { id = 4, version = 1, summary = "" })))
                    |> step (PhotosMsg Photos.Poll)
                    |> step (CropSaved (Ok preparing))
                    |> step (PhotosMsg (Photos.GotStatuses [ 2 ] (Ok (Dict.singleton 2 { state = Api.Ready, done = 9, total = 9, previewReady = True }))))
                    |> .photos
                    |> Photos.get 2
                    |> Maybe.map (.status >> .state)
                    |> Expect.equal (Just Api.Preparing)
        , describe "what a save sends first"
            [ test "an unchanged event is published at once" <|
                \_ -> loaded |> Editor.nextRequest Publish |> Expect.equal (PublishOnly 4)
            , test "a changed one is saved first" <|
                \_ -> loaded |> step (Set Editor.Title "Nytt") |> Editor.nextRequest Publish |> Expect.equal (Update 4)
            , test "a new one is created" <|
                \_ -> Editor.init Nothing |> Tuple.first |> Editor.nextRequest SaveDraft |> Expect.equal Create
            ]
        , test "an address typed while publishing gives way to the one published" <|
            \_ ->
                loaded
                    |> step (Run Publish)
                    |> step (Set Editor.Slug "min-adresse")
                    |> step (Done Publish (Ok (frozen (Fixture.event { id = 4, version = 2, summary = "Hennes" }))))
                    |> (\m -> ( m.form.slug, Editor.isDirty m ))
                    |> Expect.equal ( "kurs", False )
        , describe "moving a published event to drafts"
            [ test "hides it first, so unsaved edits never go live" <|
                \_ ->
                    loaded
                        |> step (Done Publish (Ok (published (Fixture.event { id = 4, version = 2, summary = "Hennes" }))))
                        |> step (Set Editor.Summary "Ny")
                        |> Editor.nextRequest Unpublish
                        |> Expect.equal (UnpublishOnly 4)
            , test "then saves the edits to the draft" <|
                \_ ->
                    loaded
                        |> step (Done Publish (Ok (published (Fixture.event { id = 4, version = 2, summary = "Hennes" }))))
                        |> step (Set Editor.Summary "Ny")
                        |> step (Run Unpublish)
                        |> step (Done Unpublish (Ok (Fixture.event { id = 4, version = 3, summary = "Hennes" })))
                        |> (\m -> ( m.busy, m.form.summary, Editor.nextRequest SaveDraft m ))
                        |> Expect.equal ( Just SaveDraft, "Ny", Update 4 )
            , test "a photo caption changed elsewhere meanwhile is not saved over" <|
                \_ ->
                    withMain 1300 900
                        |> step (Done Publish (Ok (published { mainEvent | version = 2 })))
                        |> step (Set Editor.Summary "Ny")
                        |> step (Run Unpublish)
                        |> step (Done Unpublish (Ok { mainEvent | version = 3, mainPhoto = Just changedPhoto }))
                        |> (\m -> ( m.busy, m.form.mainPhoto |> Maybe.map (\r -> ( r.alt, r.version )) ))
                        |> Expect.equal ( Just SaveDraft, Just ( "Deres tekst", 3 ) )
            , test "her own photo words then meet that change as a conflict" <|
                \_ ->
                    withMain 1300 900
                        |> step (Done Publish (Ok (published { mainEvent | version = 2 })))
                        |> step (SetAlt 2 "Min tekst")
                        |> step (Run Unpublish)
                        |> step (Done Unpublish (Ok { mainEvent | version = 3, mainPhoto = Just changedPhoto }))
                        |> (\m -> m.form.mainPhoto |> Maybe.map (\r -> ( r.alt, r.version )))
                        |> Expect.equal (Just ( "Min tekst", 1 ))
            , test "without edits it only hides" <|
                \_ ->
                    loaded
                        |> step (Done Publish (Ok (published (Fixture.event { id = 4, version = 2, summary = "Hennes" }))))
                        |> step (Run Unpublish)
                        |> step (Done Unpublish (Ok (Fixture.event { id = 4, version = 3, summary = "Hennes" })))
                        |> (\m -> ( m.busy, m.result ))
                        |> Expect.equal ( Nothing, Just Unpublish )
            ]
        , describe "a hidden tab"
            [ test "saves a draft with changes" <|
                \_ -> loaded |> step (Set Editor.Summary "Ny") |> step Hidden |> .busy |> Expect.equal (Just SaveDraft)
            , test "keeps a new event in the browser, where the copy cannot make it twice" <|
                \_ -> Editor.init Nothing |> Tuple.first |> step (Set Editor.Title "Ny") |> step Hidden |> (\m -> ( m.busy, m.kept )) |> Expect.equal ( Nothing, Just "/admin/arrangementer/ny" )
            , test "leaves a draft without changes alone" <|
                \_ -> loaded |> step Hidden |> .busy |> Expect.equal Nothing
            , test "leaves her photo words for her own save" <|
                -- A photo is shared: its words would change live pages too.
                \_ ->
                    withMain 1300 900
                        |> step (SetAlt 2 "Min tekst")
                        |> step (Set Editor.Summary "Ny")
                        |> step Hidden
                        |> (\m -> ( m.busy, m.sending.mainPhoto |> Maybe.map .alt, m.form.mainPhoto |> Maybe.map .alt ))
                        |> Expect.equal ( Just SaveDraft, Just "Bilde 2", Just "Min tekst" )
            , test "sends every photo by id, so a change made to one elsewhere cannot stop it" <|
                \_ ->
                    withMain 1300 900
                        |> step (SetAlt 2 "Min tekst")
                        |> step (Set Editor.Summary "Ny")
                        |> step Hidden
                        |> Editor.sent
                        |> .mainPhoto
                        |> Expect.equal (Just (Api.ById 2))
            , test "keeps her photo words unsaved, and says so, once the draft is saved" <|
                \_ ->
                    withMain 1300 900
                        |> step (SetAlt 2 "Min tekst")
                        |> step (Set Editor.Summary "Ny")
                        |> step Hidden
                        |> step (Saved SaveDraft (Ok { mainEvent | version = 2, summary = "Ny" }))
                        |> (\m -> ( m.form.mainPhoto |> Maybe.map (\r -> ( r.alt, r.version )), Editor.isDirty m, String.contains "bildene" m.announce ))
                        |> Expect.equal ( Just ( "Min tekst", 1 ), True, True )
            , test "saves nothing when only photo words changed" <|
                \_ -> withMain 1300 900 |> step (SetAlt 2 "Min tekst") |> step Hidden |> .busy |> Expect.equal Nothing
            , test "saves nothing while she must choose again after the event was hidden elsewhere" <|
                \_ ->
                    loaded
                        |> step (Done Publish (Ok (published (Fixture.event { id = 4, version = 2, summary = "Hennes" }))))
                        |> step (Set Editor.Summary "Ny")
                        |> step (Run SaveLive)
                        |> step (Saved SaveLive (Err (Api.Conflict (Just (Fixture.event { id = 4, version = 3, summary = "Deres" })) [])))
                        |> step KeepMine
                        |> step Hidden
                        |> .busy
                        |> Expect.equal Nothing
            , test "never saves a published event by itself" <|
                \_ ->
                    loaded
                        |> step (Done Publish (Ok (published (Fixture.event { id = 4, version = 2, summary = "" }))))
                        |> step (Set Editor.Summary "Ny")
                        |> step Hidden
                        |> .busy
                        |> Expect.equal Nothing
            ]
        , describe "text a closed tab left unsaved"
            [ test "comes back whole, and unsaved" <|
                \_ ->
                    let
                        typed =
                            loaded
                                |> step (Set Editor.Title "Nytt")
                                |> step (Set Editor.Slug "nytt")
                                |> step (Set Editor.Start "2026-12-01")
                                |> step (Set Editor.StartTime "10:00")
                                |> step (Set Editor.End "2026-12-02")
                                |> step (Set Editor.EndTime "15:00")
                                |> step (Set Editor.Summary "Kort")
                                |> step (Set Editor.Body "Lang")
                                |> step (Set Editor.PriceText "250,-")
                                |> step (Set Editor.TicketUrl "https://example.no")
                                |> step (SetMenu True)
                                |> step (Set Editor.MenuLabel "Meny")
                                |> step (SetCancelled True)
                                |> step AddDate
                                |> step (SetDate 0 "2026-12-05")
                                |> added Photos.Main (Fixture.photo 2)
                                |> added Photos.Extra (Fixture.photo 3)
                                |> added Photos.Poster (Fixture.photo 5)
                                |> step (SetAlt 3 "Tre")
                    in
                    broughtBack (Fixture.event { id = 4, version = 1, summary = "Hennes" }) [ Fixture.photo 2, Fixture.photo 3, Fixture.photo 5 ] typed
                        |> (\m -> ( m.form, Editor.isDirty m ))
                        |> Expect.equal ( typed.form, True )
            , test "meets an event someone else saved since as a conflict" <|
                \_ -> loaded |> step (Set Editor.Title "Nytt") |> broughtBack theirs [] |> Editor.sent |> .version |> Expect.equal 1
            , test "is no conflict when only photo words were left after her own save" <|
                -- The save as the tab was hidden can land after the copy.
                \_ ->
                    withMain 1300 900
                        |> step (Set Editor.Summary "Ny")
                        |> step (SetAlt 2 "Min tekst")
                        |> broughtBack { mainEvent | version = 2, summary = "Ny" } []
                        |> (\m -> ( Maybe.map .version m.event, m.form.mainPhoto |> Maybe.map .alt ))
                        |> Expect.equal ( Just 2, Just "Min tekst" )
            , test "takes a photo she did not describe as stored now" <|
                \_ ->
                    withMain 1300 900
                        |> step (Set Editor.Summary "Ny")
                        |> broughtBack { mainEvent | mainPhoto = Just changedPhoto } []
                        |> (\m -> Form.toInput 0 m.madeFrom m.form)
                        |> .mainPhoto
                        |> Expect.equal (Just (Api.ById 2))
            , test "lets go of a photo that is gone" <|
                \_ ->
                    withMain 1300 900
                        |> step (Set Editor.Summary "Ny")
                        |> broughtBack (Fixture.event { id = 4, version = 1, summary = "" }) []
                        |> (\m -> ( m.form.mainPhoto, m.form.summary ))
                        |> Expect.equal ( Nothing, "Ny" )
            , test "stays on offer when its photos could not be read" <|
                \_ ->
                    loaded
                        |> step (GotCopy (copyOf (step (Set Editor.Title "Nytt") loaded)))
                        |> step (BroughtBack (Err Api.Network))
                        |> .offer
                        |> Maybe.map (\o -> ( o.form.title, o.error ))
                        |> Expect.equal (Just ( "Nytt", Just Api.Network ))
            , test "is not offered when all of it is stored, or it cannot be read" <|
                \_ ->
                    [ copyOf loaded, Just "{\"title\": 1}", Just "tull", Nothing ]
                        |> List.map (\copy -> step (GotCopy copy) loaded |> (\m -> ( m.offer, m.kept )))
                        |> Expect.equal (List.repeat 4 ( Nothing, Nothing ))
            , test "is kept until it is saved" <|
                \_ ->
                    let
                        typed =
                            step (Set Editor.Summary "Ny") loaded |> (\m -> step (PreviewDue m.preview.seq) m)
                    in
                    [ typed, typed |> step (Run SaveDraft) |> step (Saved SaveDraft (Ok (Fixture.event { id = 4, version = 2, summary = "Ny" }))) ]
                        |> List.map .kept
                        |> Expect.equal [ Just "/admin/arrangementer/4", Nothing ]
            ]
        , describe "an event deleted elsewhere"
            [ test "a save says so and keeps her text" <|
                \_ ->
                    loaded
                        |> step (Set Editor.Summary "Ny")
                        |> step (Run SaveDraft)
                        |> step (Saved SaveDraft (Err gone))
                        |> (\m -> ( m.deleted, m.form.summary, m.busy ))
                        |> Expect.equal ( True, "Ny", Nothing )
            , test "a publish says so" <|
                \_ -> loaded |> step (Run Publish) |> step (Done Publish (Err gone)) |> .deleted |> Expect.equal True
            , test "a photo gone is not the event gone" <|
                \_ ->
                    loaded
                        |> step (Run SaveDraft)
                        |> step (Saved SaveDraft (Err (Api.Problems [ { code = "not_found", field = Just "mainPhoto", photoId = Just 9 } ])))
                        |> .deleted
                        |> Expect.equal False
            , test "the preview finds it too, and is drawn again" <|
                \_ ->
                    loaded
                        |> step (GotPreview loaded.preview.seq (Err gone))
                        |> (\m -> ( m.deleted, m.preview.seq > loaded.preview.seq ))
                        |> Expect.equal ( True, True )
            , test "a hidden tab then saves nothing" <|
                \_ -> deletedWith "Ny" |> step (Set Editor.Summary "Mer") |> step Hidden |> .busy |> Expect.equal Nothing
            , test "her text still counts as unsaved, and the notice's button leaves without asking" <|
                \_ ->
                    deletedWith "Ny"
                        |> (\m -> ( Editor.isDirty m, Editor.update LeaveDeleted m |> (\( _, _, out ) -> out) ))
                        |> Expect.equal ( True, Just Editor.Leave )
            ]
        , describe "the crop dialog"
            [ test "opens on the list crop when the photo is large enough" <|
                \_ -> withMain 1300 900 |> step OpenCrop |> .crop |> Maybe.map .kind |> Expect.equal (Just "card")
            , test "opens on the first crop the photo is large enough for" <|
                -- 500 px high: a 4:5 crop would be 400 wide, under 480.
                \_ -> withMain 1300 500 |> step OpenCrop |> .crop |> Maybe.map .kind |> Expect.equal (Just "banner")
            , test "a saved crop leaves the form's photo at the version it loaded" <|
                -- The answer may carry someone else's description; taking
                -- its version would let her save over it unseen.
                \_ ->
                    withMain 1300 900
                        |> step (CropSaved (Ok { changedPhoto | version = 5 }))
                        |> .form
                        |> .mainPhoto
                        |> Maybe.map .version
                        |> Expect.equal (Just 1)
            , test "keeps the frames she sent, and stays open, while «Bruk» is out" <|
                -- A late answer would otherwise close a newer dialog, and a
                -- move made meanwhile would look saved.
                \_ ->
                    let
                        sent =
                            withMain 1300 900 |> step OpenCrop |> step (CropNudge 1 0) |> step SaveCrop
                    in
                    sent
                        |> step (CropNudge 1 0)
                        |> step (GotCrop "card" { x = 0, y = 0, w = 720, h = 900 })
                        |> step CloseCrop
                        |> .crop
                        |> Maybe.map (\c -> ( c.rects, c.saving ))
                        |> Expect.equal (Maybe.map (\c -> ( c.rects, True )) sent.crop)
            , test "a moved frame not yet applied counts as unsaved" <|
                \_ ->
                    withMain 1300 900
                        |> step OpenCrop
                        |> (\m -> ( Editor.isDirty m, Editor.isDirty (step (CropNudge 1 0) m) ))
                        |> Expect.equal ( False, True )
            , test "«Bruk» with nothing moved closes without saving" <|
                \_ -> withMain 1300 900 |> step OpenCrop |> step SaveCrop |> .crop |> Expect.equal Nothing
            , test "does not open for a photo too small for every crop" <|
                \_ -> withMain 600 300 |> step OpenCrop |> .crop |> Expect.equal Nothing
            , test "a crop too narrow says the crop is, for a panorama wide enough itself" <|
                \_ -> Text.noCrop "banner" 800 |> String.contains "utsnittet blir under 800 punkter bredt" |> Expect.equal True
            ]
        , describe "the photo question names every photo it settles"
            [ test "two by their descriptions" <|
                \_ -> Text.photoConflict [ "Låven", "Tunet" ] |> String.contains "bildene «Låven» og «Tunet»" |> Expect.equal True
            , test "or counts them when one has none" <|
                \_ -> Text.photoConflict [ "Låven", "" ] |> String.contains "2 av bildene her" |> Expect.equal True
            , test "claims no other page it may not be on" <|
                -- The other admin may have changed it through this event.
                \_ -> Text.photoConflict [ "Låven" ] |> String.contains "kan også vises andre steder" |> Expect.equal True
            , test "promises the rest is saved only when the event itself is unchanged" <|
                \_ ->
                    [ Text.photoConflictChoice False, Text.photoConflictChoice True ]
                        |> List.map (String.contains "lagres uansett")
                        |> Expect.equal [ True, False ]
            ]
        , describe "a photographer typed into the dialog"
            [ test "is unsaved work" <|
                \_ ->
                    loaded
                        |> step (PhotosMsg (Photos.OpenPhotographer 2 Nothing))
                        |> step (PhotosMsg (Photos.DialogName "Ola"))
                        |> Editor.isDirty
                        |> Expect.equal True
            , test "but the dialog opened on one is not" <|
                \_ ->
                    loaded
                        |> step (PhotosMsg (Photos.GotPhotographers (Ok [ { id = 3, name = "Ola", url = "" } ])))
                        |> step (PhotosMsg (Photos.OpenPhotographer 2 (Just { id = 3, name = "Ola", url = "" })))
                        |> Editor.isDirty
                        |> Expect.equal False
            ]
        , test "a form typed back to what is stored while another text is being saved is not saved" <|
            \_ ->
                loaded
                    |> step (Set Editor.Title "Nytt")
                    |> step (Run SaveDraft)
                    |> step (Set Editor.Title "Kurs")
                    |> Editor.isDirty
                    |> Expect.equal True
        , test "calling it off is an edit like any other, saved with the rest" <|
            \_ ->
                loaded
                    |> step (SetCancelled True)
                    |> (\m -> ( Editor.isDirty m, step (Run SaveDraft) m |> Editor.sent |> .cancelled ))
                    |> Expect.equal ( True, True )
        , test "a ready photo without a preview is not waited for" <|
            -- An old photo too thin for one: none is coming.
            \_ ->
                let
                    p =
                        Fixture.photo 2

                    s =
                        p.status
                in
                Photos.isPending { p | status = { s | previewReady = False } } |> Expect.equal False
        , test "the form is what was loaded" <|
            \_ -> loaded.form |> Expect.equal (Form.fromEvent (Fixture.event { id = 4, version = 1, summary = "Hennes" }))
        ]
