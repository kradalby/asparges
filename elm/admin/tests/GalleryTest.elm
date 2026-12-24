module GalleryTest exposing (suite)

import Api
import Dict
import Expect
import Fixture
import Html.Attributes as A
import Page.Gallery as Gallery exposing (Msg(..), OrderSave(..), Save(..))
import Photos
import Test exposing (Test, describe, test)
import Test.Html.Query as Query
import Test.Html.Selector as Selector
import Ui


loaded : List Int -> Gallery.Model
loaded ids =
    Gallery.init |> Tuple.first |> step (Loaded (Ok (List.map Fixture.photo ids)))


step : Msg -> Gallery.Model -> Gallery.Model
step msg model =
    Gallery.update msg model |> Tuple.first


suite : Test
suite =
    describe "Gallery"
        [ test "adds no photo before the gallery is read" <|
            \_ ->
                Gallery.init
                    |> Tuple.first
                    |> Gallery.view
                    |> Query.fromHtml
                    |> Query.find [ Selector.id "legg-til-bilder" ]
                    |> Query.has [ Selector.attribute (A.disabled True) ]
        , describe "merge"
            [ test "a photo someone else added is kept, at the end" <|
                \_ -> Gallery.merge { mine = [ 2, 1 ], known = [ 1, 2 ], server = [ 1, 2, 9 ] } |> Expect.equal [ 2, 1, 9 ]
            , test "her own new photo is kept" <|
                \_ -> Gallery.merge { mine = [ 1, 2, 7 ], known = [ 1, 2 ], server = [ 1, 2 ] } |> Expect.equal [ 1, 2, 7 ]
            , test "one she took out stays out" <|
                \_ -> Gallery.merge { mine = [ 2 ], known = [ 1, 2 ], server = [ 1, 2 ] } |> Expect.equal [ 2 ]
            , test "one taken out elsewhere stays out" <|
                \_ -> Gallery.merge { mine = [ 2, 1 ], known = [ 1, 2 ], server = [ 2 ] } |> Expect.equal [ 2 ]
            , test "her addition keeps another admin's move" <|
                \_ -> Gallery.merge { mine = [ 1, 2, 3 ], known = [ 1, 2 ], server = [ 2, 1 ] } |> Expect.equal [ 2, 1, 3 ]
            , test "her move of her own new photo is kept" <|
                \_ -> Gallery.merge { mine = [ 1, 3, 2 ], known = [ 1, 2 ], server = [ 1, 2 ] } |> Expect.equal [ 1, 3, 2 ]
            , test "her removal keeps another admin's move and addition" <|
                \_ -> Gallery.merge { mine = [ 1, 3 ], known = [ 1, 2, 3 ], server = [ 3, 9, 2, 1 ] } |> Expect.equal [ 3, 9, 1 ]
            ]
        , test "a photo moved to either end keeps focus on a button it can still use" <|
            \_ ->
                [ Ui.movedFocus 3 0 -1, Ui.movedFocus 3 2 1, Ui.movedFocus 3 1 -1 ]
                    |> Expect.equal [ "flytt-senere-0", "flytt-tidligere-2", "flytt-tidligere-1" ]
        , describe "order saves"
            [ test "a second move waits for the save that is out" <|
                \_ ->
                    loaded [ 1, 2, 3 ]
                        |> step (Move 0 1)
                        |> step (Move 1 1)
                        |> (\m -> ( m.orderSave, m.order ))
                        |> Expect.equal ( Reading, [ 2, 3, 1 ] )
            , test "an answer for an older order sends the newer one again" <|
                \_ ->
                    loaded [ 1, 2, 3 ]
                        |> step (Move 0 1)
                        |> step (GotCurrent (Ok (List.map Fixture.photo [ 1, 2, 3 ])))
                        |> step (Move 1 1)
                        |> step (OrderSaved (Ok (List.map Fixture.photo [ 2, 1, 3 ])))
                        |> (\m -> ( m.orderSave, m.savedOrder, m.order ))
                        |> Expect.equal ( Reading, [ 2, 1, 3 ], [ 2, 3, 1 ] )
            , test "a change made while the gallery is read is in the save" <|
                \_ ->
                    loaded [ 1, 2, 3 ]
                        |> step (Move 0 1)
                        |> step (RemoveFromGallery 3)
                        |> step (GotCurrent (Ok (List.map Fixture.photo [ 1, 2, 3 ])))
                        |> (\m -> ( m.orderSave, m.order ))
                        |> Expect.equal ( Writing, [ 2, 1 ] )
            , test "nothing is left to save once the server has her order" <|
                \_ ->
                    loaded [ 1, 2 ]
                        |> step (Move 0 1)
                        |> step (GotCurrent (Ok (List.map Fixture.photo [ 1, 2 ])))
                        |> step (OrderSaved (Ok (List.map Fixture.photo [ 2, 1 ])))
                        |> (\m -> ( m.orderSave, Gallery.isDirty m ))
                        |> Expect.equal ( Idle, False )
            , test "a write that meets someone else's change reads and merges again" <|
                \_ ->
                    loaded [ 1, 2 ]
                        |> step (Move 0 1)
                        |> step (GotCurrent (Ok (List.map Fixture.photo [ 1, 2 ])))
                        |> step (OrderSaved (Err (Api.Conflict Nothing [])))
                        |> (\m -> ( m.orderSave, m.order, m.orderFailed ))
                        |> Expect.equal ( Reading, [ 2, 1 ], Nothing )
            , test "a photo added and then taken out elsewhere between two reads stays out" <|
                \_ ->
                    loaded [ 1, 2 ]
                        |> step (Move 0 1)
                        |> step (GotCurrent (Ok (List.map Fixture.photo [ 1, 2, 9 ])))
                        |> step (OrderSaved (Err (Api.Conflict Nothing [])))
                        |> step (GotCurrent (Ok (List.map Fixture.photo [ 1, 2 ])))
                        |> .order
                        |> Expect.equal [ 2, 1 ]
            , test "another admin's new photo survives her move" <|
                \_ ->
                    loaded [ 1, 2 ]
                        |> step (Move 0 1)
                        |> step (GotCurrent (Ok (List.map Fixture.photo [ 1, 2, 9 ])))
                        |> (\m -> ( m.order, Photos.get 9 m.photos |> Maybe.map .id ))
                        |> Expect.equal ( [ 2, 1, 9 ], Just 9 )
            ]
        , describe "a photo's description and photographer"
            [ test "a photographer change that failed is still hers, and unsaved" <|
                \_ ->
                    loaded [ 1 ]
                        |> step (SetPhotographer 1 (Just 5))
                        |> step (PhotoSaved 1 (Err Api.Network))
                        |> (\m -> ( Gallery.creditOf 1 m, Gallery.isDirty m ))
                        |> Expect.equal ( Just 5, True )
            , test "a saved photographer is no longer pending" <|
                \_ ->
                    loaded [ 1 ]
                        |> step (SetPhotographer 1 (Just 5))
                        |> step (PhotoSaved 1 (Ok (Fixture.photoWith { id = 1, width = 1300, height = 900, alt = "Bilde 1", photographer = Just 5, state = "ready" })))
                        |> (\m -> ( Gallery.creditOf 1 m, Dict.isEmpty m.credits, Gallery.isDirty m ))
                        |> Expect.equal ( Just 5, True, False )
            , test "a second edit of a photo waits for the first to be saved" <|
                \_ ->
                    loaded [ 1 ]
                        |> step (SetAlt 1 "Hagen")
                        |> step (SavePhoto 1)
                        |> step (SetCaption 1 "Juni")
                        |> step (SavePhoto 1)
                        |> .saves
                        |> Dict.get 1
                        |> Expect.equal (Just (Saving True))
            , test "then it goes out, made from the version the first one made" <|
                \_ ->
                    let
                        saved =
                            Fixture.photoWith { id = 1, width = 1300, height = 900, alt = "Hagen", photographer = Nothing, state = "ready" }
                    in
                    loaded [ 1 ]
                        |> step (SetAlt 1 "Hagen")
                        |> step (SavePhoto 1)
                        |> step (SetCaption 1 "Juni")
                        |> step (SavePhoto 1)
                        |> step (PhotoSaved 1 (Ok { saved | version = 2 }))
                        |> (\m -> ( Dict.get 1 m.saves, Photos.get 1 m.photos |> Maybe.map .version ))
                        |> Expect.equal ( Just (Saving False), Just 2 )
            , test "an answer does not say saved while a later field is still unsent" <|
                \_ ->
                    let
                        saved =
                            Fixture.photoWith { id = 1, width = 1300, height = 900, alt = "Hagen", photographer = Nothing, state = "ready" }
                    in
                    loaded [ 1 ]
                        |> step (SetAlt 1 "Hagen")
                        |> step (SavePhoto 1)
                        |> step (SetCaption 1 "Juni")
                        |> step (PhotoSaved 1 (Ok { saved | version = 2 }))
                        |> (\m -> ( Dict.get 1 m.saves, m.announce, Gallery.isDirty m ))
                        |> Expect.equal ( Nothing, "", True )
            , test "someone else's change keeps what she typed, over their photo" <|
                \_ ->
                    let
                        p =
                            Fixture.photo 1

                        stored =
                            { p | caption = "Deres", version = 2 }
                    in
                    loaded [ 1 ]
                        |> step (SetAlt 1 "Min")
                        |> step (SavePhoto 1)
                        |> step (PhotoSaved 1 (Err (Api.Conflict Nothing [ stored ])))
                        |> (\m -> ( Dict.get 1 m.alts, Photos.get 1 m.photos |> Maybe.map (\x -> ( x.caption, x.version )), Gallery.isDirty m ))
                        |> Expect.equal ( Just "Min", Just ( "Deres", 2 ), True )
            , test "a read under her unsaved change does not move the version it is made from" <|
                \_ ->
                    let
                        p =
                            Fixture.photo 1
                    in
                    loaded [ 1 ]
                        |> step (SetAlt 1 "Min")
                        |> step (SavePhoto 1)
                        |> step (PhotoSaved 1 (Err Api.Network))
                        |> step (GotCurrent (Ok [ { p | alt = "Deres", version = 2 } ]))
                        |> Gallery.photoInput 1
                        |> (\i -> ( i.alt, i.version ))
                        |> Expect.equal ( "Min", 1 )
            , test "«Bruk min» sends her words over their version" <|
                \_ ->
                    let
                        p =
                            Fixture.photo 1
                    in
                    loaded [ 1 ]
                        |> step (SetAlt 1 "Min")
                        |> step (SavePhoto 1)
                        |> step (PhotoSaved 1 (Err (Api.Conflict Nothing [ { p | alt = "Deres", version = 2 } ])))
                        |> step (KeepMine 1)
                        |> (\m -> ( Dict.get 1 m.saves, Gallery.photoInput 1 m |> (\i -> ( i.alt, i.version )) ))
                        |> Expect.equal ( Just (Saving False), ( "Min", 2 ) )
            , test "an older read landing after her save leaves what she saved" <|
                \_ ->
                    let
                        p =
                            Fixture.photo 1
                    in
                    loaded [ 1 ]
                        |> step (Move 0 1)
                        |> step (SetAlt 1 "Min")
                        |> step (SavePhoto 1)
                        |> step (PhotoSaved 1 (Ok { p | alt = "Min", version = 2 }))
                        |> step (GotCurrent (Ok [ p ]))
                        |> (\m -> ( Gallery.photoInput 1 m |> (\i -> ( i.alt, i.version )), Gallery.isDirty m ))
                        |> Expect.equal ( ( "Min", 2 ), False )
            , test "taking theirs drops what she typed" <|
                \_ ->
                    let
                        p =
                            Fixture.photo 1
                    in
                    loaded [ 1 ]
                        |> step (SetAlt 1 "Min")
                        |> step (SavePhoto 1)
                        |> step (PhotoSaved 1 (Err (Api.Conflict Nothing [ { p | version = 2 } ])))
                        |> step (TakeStored 1)
                        |> Gallery.isDirty
                        |> Expect.equal False
            , test "a photographer dialog holds still while it saves, and its answer credits its photo" <|
                -- Closed or changed meanwhile, she would believe the save
                -- undone, or her later typing kept.
                \_ ->
                    loaded [ 1, 2 ]
                        |> step (PhotosMsg (Photos.OpenPhotographer 1 Nothing))
                        |> step (PhotosMsg (Photos.DialogName "Anita"))
                        |> step (PhotosMsg Photos.SavePhotographer)
                        |> step (PhotosMsg Photos.CloseDialog)
                        |> step (PhotosMsg (Photos.DialogName "Anita B"))
                        |> (\m -> ( m.photos.dialog |> Maybe.map .name, step (PhotosMsg (Photos.SavedPhotographer 1 (Ok { id = 7, name = "Anita", url = "" }))) m ))
                        |> (\( name, m ) -> ( name, Gallery.creditOf 1 m, m.photos.dialog ))
                        |> Expect.equal ( Just "Anita", Just 7, Nothing )
            , test "the delete question holds still while the delete is out" <|
                \_ ->
                    loaded [ 1 ]
                        |> step (AskDelete 1)
                        |> step ConfirmDelete
                        |> step CloseDelete
                        |> .delete
                        |> Expect.notEqual Nothing
            , test "a hidden tab saves the photo she was writing about, and no other" <|
                \_ -> loaded [ 1, 2 ] |> step (SetAlt 1 "Ny") |> step Hidden |> .saves |> Expect.equal (Dict.singleton 1 (Saving False))
            , test "a description saved trimmed leaves nothing unsaved" <|
                \_ ->
                    loaded [ 1 ]
                        |> step (SetAlt 1 "Hagen i juni ")
                        |> step (SavePhoto 1)
                        |> step (PhotoSaved 1 (Ok (Fixture.photoWith { id = 1, width = 1300, height = 900, alt = "Hagen i juni", photographer = Nothing, state = "ready" })))
                        |> Gallery.isDirty
                        |> Expect.equal False
            , test "a save still out counts as unsaved, even with the words typed back" <|
                \_ ->
                    loaded [ 1 ]
                        |> step (SetAlt 1 "Ny")
                        |> step (SavePhoto 1)
                        |> step (SetAlt 1 "Bilde 1")
                        |> Gallery.isDirty
                        |> Expect.equal True
            , test "a photo she deleted leaves nothing unsaved" <|
                \_ ->
                    loaded [ 1, 2 ]
                        |> step (SetAlt 2 "Ny")
                        |> step (AskDelete 2)
                        |> step ConfirmDelete
                        |> step (Deleted 2 (Ok ()))
                        |> Gallery.isDirty
                        |> Expect.equal False
            , test "a photo she took out leaves nothing unsaved" <|
                \_ ->
                    loaded [ 1, 2 ]
                        |> step (SetAlt 2 "Ny")
                        |> step (RemoveFromGallery 2)
                        |> step (GotCurrent (Ok (List.map Fixture.photo [ 1, 2 ])))
                        |> step (OrderSaved (Ok [ Fixture.photo 1 ]))
                        |> Gallery.isDirty
                        |> Expect.equal False
            , test "a photo someone else took out drops her change to it, and says so" <|
                \_ ->
                    loaded [ 1, 2, 3 ]
                        |> step (SetAlt 3 "Ny")
                        |> step (Move 0 1)
                        |> step (GotCurrent (Ok (List.map Fixture.photo [ 1, 2 ])))
                        |> (\m -> ( String.contains "tatt et bilde du endret" m.announce, m |> step (OrderSaved (Ok (List.map Fixture.photo [ 2, 1 ]))) |> Gallery.isDirty ))
                        |> Expect.equal ( True, False )
            ]
        , test "a photo deleted elsewhere is no longer followed" <|
            \_ ->
                Gallery.init
                    |> Tuple.first
                    |> step (Loaded (Ok [ Fixture.photoWith { id = 2, width = 1300, height = 900, alt = "", photographer = Nothing, state = "preparing" } ]))
                    |> step (PhotosMsg (Photos.GotStatuses [ 2 ] (Ok Dict.empty)))
                    |> (\m -> Photos.get 2 m.photos |> Maybe.map (\p -> ( p.status.state, Photos.isPending p )))
                    |> Expect.equal (Just ( Api.Failed "not_found", False ))
        , test "a deleted photo is no longer followed" <|
            \_ ->
                Gallery.init
                    |> Tuple.first
                    |> step (Loaded (Ok [ Fixture.photo 1, Fixture.photoWith { id = 2, width = 1300, height = 900, alt = "", photographer = Nothing, state = "preparing" } ]))
                    |> step (AskDelete 2)
                    |> step ConfirmDelete
                    |> step (Deleted 2 (Ok ()))
                    |> (\m -> ( m.order, Photos.get 2 m.photos ))
                    |> Expect.equal ( [ 1 ], Nothing )
        , describe "a photo already gone"
            [ test "is deleted as she asked" <|
                \_ ->
                    loaded [ 1, 2 ]
                        |> step (AskDelete 2)
                        |> step ConfirmDelete
                        |> step (Deleted 2 (Err gone))
                        |> (\m -> ( m.order, m.delete == Nothing ))
                        |> Expect.equal ( [ 1 ], True )
            , test "takes its card and her change to it away" <|
                \_ ->
                    loaded [ 1, 2 ]
                        |> step (SetAlt 2 "Ny")
                        |> step (SavePhoto 2)
                        |> step (PhotoSaved 2 (Err gone))
                        |> (\m -> ( m.order, Gallery.isDirty m ))
                        |> Expect.equal ( [ 1 ], False )
            ]
        ]


gone : Api.Error
gone =
    Api.Problems [ { code = "not_found", field = Nothing, photoId = Nothing } ]
